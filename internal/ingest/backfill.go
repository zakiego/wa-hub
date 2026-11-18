package ingest

import (
	"context"
	"fmt"
	"log"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zakiego/wa-hub/internal/store"
)

// Port of src/ingest/backfill.ts.
//
// Pulls each chat's older history from the phone, the way WhatsApp Web does
// when you scroll up: the 50 messages before the oldest one stored, chat by
// chat, until a request brings nothing older.
//
// The one thing this loop sends: a history request (a peer data operation) to
// the account's own phone. It never reaches a customer. Answers arrive as
// wm.history_sync chunks with syncType ON_DEMAND, which the store applies
// like any history chunk; the ingestor then calls Answered.
//
// Paced like a person, not a script (pace.go): one request in flight, a
// random gap between requests, breaks, hourly and daily caps, nothing at
// night, and slow retries for a chat the phone didn't answer. A full backfill
// takes days, on purpose.

const (
	PageSize           = 50
	AnswerMs     int64 = 60_000
	RetryMs      int64 = 30 * 60_000
	MaxMisses          = 3
	BackfillIdle int64 = 5 * 60_000
)

// BackfillStore is what the backfill reads and writes. *store.Store implements it.
type BackfillStore interface {
	NextBackfill(ctx context.Context, now int64) (*store.BackfillTarget, error)
	OldestMessage(ctx context.Context, chatID int64) (*store.Oldest, error)
	MarkBackfill(ctx context.Context, chatID int64, o store.BackfillOutcome) error
}

type BackfillOptions struct {
	Store BackfillStore
	// Pacer is the account's one pace, shared with every other background
	// loop. Step takes a slot right before it sends. Nil means unpaced (tests).
	Pacer *Pacer
	// Request is the open socket's requester, or nil while it's down.
	Request  func() HistoryRequest
	Log      func(string)
	Now      func() int64
	AnswerMs int64 // 0 means AnswerMs
	Sleep    func(ctx context.Context, ms int64, wake <-chan struct{})
}

type Backfill struct {
	o        BackfillOptions
	stepping atomic.Bool
	wake     chan struct{}

	mu     sync.Mutex
	waiter chan bool
}

func NewBackfill(o BackfillOptions) *Backfill {
	if o.Log == nil {
		o.Log = func(m string) { log.Print(m) }
	}
	if o.AnswerMs == 0 {
		o.AnswerMs = AnswerMs
	}
	if o.Sleep == nil {
		o.Sleep = sleep
	}
	return &Backfill{o: o, wake: make(chan struct{}, 1)}
}

// Stepping is true while a step runs, so the photo loop yields to it.
func (b *Backfill) Stepping() bool { return b.stepping.Load() }

// Answered is called by the ingestor once an ON_DEMAND history chunk has been stored.
func (b *Backfill) Answered() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.waiter != nil {
		b.waiter <- true // one slot, and the waiter is cleared, so this never blocks
		b.waiter = nil
	}
}

// Wake is called when the socket opens, so a waiting loop starts at once.
func (b *Backfill) Wake() {
	select {
	case b.wake <- struct{}{}:
	default:
	}
}

func (b *Backfill) logf(format string, a ...any) { b.o.Log(fmt.Sprintf(format, a...)) }

func (b *Backfill) clearWaiter(ch chan bool) {
	b.mu.Lock()
	if b.waiter == ch {
		b.waiter = nil
	}
	b.mu.Unlock()
}

// Step is one request for one chat, and its outcome recorded. It returns
// offline, idle, paced (another loop took the pace first), older, done,
// missed or failed.
func (b *Backfill) Step(ctx context.Context) (string, error) {
	request := b.o.Request()
	if request == nil {
		return "offline", nil
	}
	target, err := b.o.Store.NextBackfill(ctx, b.o.Now())
	if err != nil {
		return "", err
	}
	if target == nil {
		return "idle", nil
	}
	if b.o.Pacer != nil && b.o.Pacer.Take(b.o.Now()) > 0 {
		return "paced", nil
	}

	answer := make(chan bool, 1)
	b.mu.Lock()
	b.waiter = answer
	b.mu.Unlock()

	if err := request(ctx, target.JID, target.Oldest.WaMessageID, target.Oldest.FromMe, target.Oldest.SentAt, PageSize); err != nil {
		b.clearWaiter(answer)
		b.logf("[backfill] request for chat %d failed: %s", target.ChatID, err)
		now := b.o.Now()
		if err := b.o.Store.MarkBackfill(ctx, target.ChatID, store.BackfillOutcome{Now: now, RetryAt: now + RetryMs, MaxMisses: MaxMisses}); err != nil {
			return "", err
		}
		return "failed", nil
	}

	t := time.NewTimer(time.Duration(b.o.AnswerMs) * time.Millisecond)
	ok := false
	select {
	case ok = <-answer:
	case <-t.C:
	case <-ctx.Done():
	}
	t.Stop()
	b.clearWaiter(answer)

	after, err := b.o.Store.OldestMessage(ctx, target.ChatID)
	if err != nil {
		return "", err
	}
	older := after != nil && after.SentAt < target.Oldest.SentAt
	now := b.o.Now()
	if err := b.o.Store.MarkBackfill(ctx, target.ChatID, store.BackfillOutcome{
		Older: older, Answered: ok, Now: now, RetryAt: now + RetryMs, MaxMisses: MaxMisses,
	}); err != nil {
		return "", err
	}
	result := "missed"
	switch {
	case older:
		result = "older"
	case ok:
		result = "done"
	}
	b.logf("[backfill] chat %d: %s", target.ChatID, result)
	return result, nil
}

func (b *Backfill) paceWait() int64 {
	if b.o.Pacer == nil {
		return 0
	}
	return b.o.Pacer.Wait(b.o.Now())
}

// Run steps until ctx ends. Before each step it asks the pacer how long to
// wait, so a wake (the socket opening) never skips the pace: the loop just
// asks again, and Step claims the slot with Take.
func (b *Backfill) Run(ctx context.Context) {
	for ctx.Err() == nil {
		wait := BackfillIdle
		if b.o.Request() != nil {
			wait = b.paceWait()
		}
		if wait == 0 {
			b.stepping.Store(true)
			result, err := b.Step(ctx)
			b.stepping.Store(false)
			if err != nil {
				b.logf("[backfill] step failed: %s", err)
				result = "failed"
			}
			if err != nil || result == "offline" || result == "idle" {
				// A database error waits too, so it can't spin the loop.
				wait = BackfillIdle
			} else {
				// A request that went out set the pacer's next gap; asking again reads it.
				wait = b.paceWait()
			}
		}
		if wait <= 0 {
			if b.o.Pacer == nil {
				wait = BackfillIdle // unpaced: never spin
			} else {
				continue
			}
		}
		b.o.Sleep(ctx, wait, b.wake)
	}
}
