package ingest

import (
	"context"
	"fmt"
	"log"
	"math"
	"math/rand/v2"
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
//
// On top of the shared pace, the backfill rests a few hours after each
// request (GapMinMs to GapMaxMs). The phone shows a "Finished syncing with
// WhatsApp on Google Chrome" notification for every answer, so at the
// pace's speed it buzzed up to 30 times an hour. Photos keep using the slots
// while the backfill rests; their lookups notify nobody.

const (
	PageSize           = 50
	AnswerMs     int64 = 60_000
	RetryMs      int64 = 30 * 60_000
	MaxMisses          = 3
	BackfillIdle int64 = 5 * 60_000
	// The rest after each request, picked fresh each time: a few phone
	// notifications a day instead of dozens an hour.
	BackfillGapMinMs int64 = 2 * 60 * 60_000
	BackfillGapMaxMs int64 = 4 * 60 * 60_000
)

// BackfillStore is what the backfill reads and writes. *store.Store implements it.
type BackfillStore interface {
	NextBackfill(ctx context.Context, now int64) (*store.BackfillTarget, error)
	OldestMessage(ctx context.Context, chatID int64) (*store.Oldest, error)
	MarkBackfill(ctx context.Context, chatID int64, o store.BackfillOutcome) error
}

// lastBackfillStore is optional: a store that knows when the last request
// went out lets a restart keep resting instead of asking at once.
type lastBackfillStore interface {
	LastBackfill(ctx context.Context, now int64) (int64, error)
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
	// The rest after each request goes out, a random length in
	// [GapMinMs, GapMaxMs). Zero GapMaxMs means no rest (tests).
	GapMinMs, GapMaxMs int64
	// Random returns a number in [0, 1). Nil means math/rand.
	Random func() float64
}

type Backfill struct {
	o    BackfillOptions
	wake chan struct{}
	// No request before this time (ms). Zero means none yet.
	restUntil atomic.Int64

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
	if o.Random == nil {
		o.Random = rand.Float64
	}
	return &Backfill{o: o, wake: make(chan struct{}, 1)}
}

// Resting is how long until the backfill may send again, 0 when it may now.
func (b *Backfill) Resting(now int64) int64 {
	return max(b.restUntil.Load()-now, 0)
}

// rest starts the gap after a request that went out at now.
func (b *Backfill) rest(now int64) {
	if b.o.GapMaxMs <= 0 {
		return
	}
	b.restUntil.Store(now + b.o.GapMinMs + int64(math.Floor(b.o.Random()*float64(b.o.GapMaxMs-b.o.GapMinMs))))
}

// Resume picks the rest back up after a restart, from the last request the
// store knows about. Without it a deploy would ask the phone at once.
func (b *Backfill) Resume(ctx context.Context) {
	ls, ok := b.o.Store.(lastBackfillStore)
	if !ok || b.o.GapMaxMs <= 0 {
		return
	}
	now := b.o.Now()
	last, err := ls.LastBackfill(ctx, now)
	if err != nil {
		b.logf("[backfill] could not read the last request: %s", err)
		return
	}
	if last > 0 {
		b.rest(last)
		if r := b.Resting(now); r > 0 {
			b.logf("[backfill] resting %d min after the last request", r/60_000)
		}
	}
}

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
// offline, idle, resting (the gap after the last request), paced (another
// loop took the pace first), older, done, missed or failed.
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
	if b.Resting(b.o.Now()) > 0 {
		return "resting", nil
	}
	if b.o.Pacer != nil && b.o.Pacer.Take(b.o.Now()) > 0 {
		return "paced", nil
	}
	b.rest(b.o.Now())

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

// paceWait is how long until both the pace and the rest allow a request.
func (b *Backfill) paceWait() int64 {
	now := b.o.Now()
	wait := b.Resting(now)
	if b.o.Pacer != nil {
		wait = max(wait, b.o.Pacer.Wait(now))
	}
	return wait
}

// Run steps until ctx ends. Before each step it asks the pacer how long to
// wait, so a wake (the socket opening) never skips the pace: the loop just
// asks again, and Step claims the slot with Take.
func (b *Backfill) Run(ctx context.Context) {
	b.Resume(ctx)
	for ctx.Err() == nil {
		wait := BackfillIdle
		if b.o.Request() != nil {
			wait = b.paceWait()
		}
		if wait == 0 {
			result, err := b.Step(ctx)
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
