package ingest

import (
	"math"
	"math/rand/v2"
	"sync"

	"github.com/zakiego/wa-hub/internal/pairing"
)

// Port of src/ingest/backoff.ts.
//
// When to reconnect, and when to stop trying. A storm of reconnects after a
// protocol change looks like a bot to WhatsApp, so the socket backs off from
// 5 s to 10 min with full jitter, and never dials more than MaxPerHour times
// in any rolling hour.

const (
	BaseMs     int64 = 5_000
	CapMs      int64 = 10 * 60_000
	MaxPerHour       = 6
	// A connection that stayed open this long resets the backoff.
	StableMs int64 = 10 * 60_000
)

// ParkCodes are disconnect codes that mean "a person has to act": park
// instead of redialing. 405 is new in the Go port: whatsmeow reports an
// outdated client that way, and redialing with the same build can't succeed.
var ParkCodes = map[int]string{
	401: pairing.ReasonLoggedOut,
	403: "forbidden: the account may be restricted or banned",
	405: "client outdated: update whatsmeow and redeploy",
	440: "replaced: another session took over this device",
	463: "temporarily restricted by WhatsApp (463)",
}

type Backoff struct {
	mu      sync.Mutex
	attempt int
	dials   []int64
	random  func() float64
}

// NewBackoff takes the jitter source; nil means math/rand.
func NewBackoff(random func() float64) *Backoff {
	if random == nil {
		random = rand.Float64
	}
	return &Backoff{random: random}
}

// Opened is called when the socket closes after it was open since openedAt;
// a long-lived connection earns a fresh start.
func (b *Backoff) Opened(openedAt, closedAt int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if closedAt-openedAt >= StableMs {
		b.attempt = 0
	}
}

// Next is the milliseconds to wait before the next dial, from now.
func (b *Backoff) Next(now int64) int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	exp := CapMs
	if b.attempt < 30 {
		exp = min(CapMs, BaseMs<<b.attempt)
	}
	b.attempt++
	// Full jitter, but never under the base: a burst of closes still waits.
	wait := max(BaseMs, int64(math.Floor(b.random()*float64(exp))))
	kept := b.dials[:0]
	for _, t := range b.dials {
		if t > now-Hour {
			kept = append(kept, t)
		}
	}
	b.dials = kept
	if len(b.dials) >= MaxPerHour {
		wait = max(wait, b.dials[0]+Hour-now)
	}
	b.dials = append(b.dials, now+wait)
	return wait
}
