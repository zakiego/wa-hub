package ingest

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math/rand/v2"
	"time"

	"github.com/zakiego/wa-hub/internal/db"
	"github.com/zakiego/wa-hub/internal/outbox"
)

// The one thing this process sends to people (README rule 1, ADR 0009): a
// text a person wrote in the dashboard, or a client with the send scope
// queued. One at a time, each at most once, with a short pause between two
// so a burst reads like typing and not like a script. Nothing here writes a
// text of its own, retries one, or sends on a schedule.

const (
	// SendTimeoutMs is how long one send may take before it is recorded as
	// failed.
	SendTimeoutMs int64 = 30_000
	// SendGapMinMs to SendGapMaxMs is the pause after a send before the next.
	SendGapMinMs int64 = 600
	SendGapMaxMs int64 = 1_800
)

// ErrSendUnconfirmed is a send the socket wrote but WhatsApp didn't confirm.
// wasocket wraps whatsmeow's timeout in it.
var ErrSendUnconfirmed = errors.New("send not confirmed")

// SendRequest is the open socket's text send: the id WhatsApp gave it.
type SendRequest func(ctx context.Context, chatJID, body string) (id string, err error)

type OutboxOptions struct {
	DB      db.DB
	Account string
	// Request is the open socket's send, nil while it's down.
	Request func() SendRequest
	Now     func() int64
	Log     func(string)
	// Sleep waits ms or until ctx ends. Nil means a timer.
	Sleep func(ctx context.Context, ms int64)
	// Gap picks the pause after a send. Nil means a random one.
	Gap func() int64
}

type Outbox struct{ o OutboxOptions }

func NewOutbox(o OutboxOptions) *Outbox {
	if o.Log == nil {
		o.Log = func(m string) { log.Print(m) }
	}
	if o.Sleep == nil {
		o.Sleep = func(ctx context.Context, ms int64) {
			t := time.NewTimer(time.Duration(ms) * time.Millisecond)
			defer t.Stop()
			select {
			case <-t.C:
			case <-ctx.Done():
			}
		}
	}
	if o.Gap == nil {
		o.Gap = func() int64 { return SendGapMinMs + rand.Int64N(SendGapMaxMs-SendGapMinMs+1) }
	}
	return &Outbox{o: o}
}

// Run sends queued texts until ctx ends.
func (b *Outbox) Run(ctx context.Context) {
	if n, err := outbox.Recover(ctx, b.o.DB, b.o.Account, b.o.Now()); err != nil {
		b.o.Log(fmt.Sprintf("[outbox] could not check for interrupted sends: %s", err))
	} else if n > 0 {
		b.o.Log(fmt.Sprintf("[outbox] %d send(s) were interrupted by the last stop and are marked failed", n))
	}
	for ctx.Err() == nil {
		sent, err := b.RunOnce(ctx)
		if err != nil && ctx.Err() == nil {
			b.o.Log(fmt.Sprintf("[outbox] %s", err))
		}
		if sent {
			b.o.Sleep(ctx, b.o.Gap())
			continue
		}
		b.o.Sleep(ctx, outbox.PollMs)
	}
}

// RunOnce sends at most one text. sent says whether the socket was asked.
// While the socket is down nothing is taken, and rows that waited too long
// are failed instead.
func (b *Outbox) RunOnce(ctx context.Context) (sent bool, err error) {
	now := b.o.Now()
	send := b.o.Request()
	if send == nil {
		_, err := outbox.Expire(ctx, b.o.DB, b.o.Account, now)
		return false, err
	}
	job, err := outbox.Take(ctx, b.o.DB, b.o.Account, now)
	if err != nil || job == nil {
		return false, err
	}
	sctx, cancel := context.WithTimeout(ctx, time.Duration(SendTimeoutMs)*time.Millisecond)
	id, sendErr := send(sctx, job.ChatJID, job.Body)
	cancel()
	// Recorded even while stopping: the text has left, or it hasn't.
	rctx := context.WithoutCancel(ctx)
	if sendErr != nil {
		b.o.Log(fmt.Sprintf("[outbox] send %d failed: %s", job.ID, sendErr))
		why := "WhatsApp did not take it: " + sendErr.Error()
		// A timeout comes after the message went out on the socket: WhatsApp
		// may have it. Saying "not sent" would invite a second copy.
		if errors.Is(sendErr, context.DeadlineExceeded) || errors.Is(sendErr, context.Canceled) || errors.Is(sendErr, ErrSendUnconfirmed) {
			why = outbox.ReasonUnconfirmed
		}
		return true, outbox.Fail(rctx, b.o.DB, job.ID, why, b.o.Now())
	}
	return true, outbox.Sent(rctx, b.o.DB, job.ID, id, b.o.Now())
}
