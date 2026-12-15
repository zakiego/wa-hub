// Package ingest holds the loops of the ingest process: the shared pace, the
// socket lifecycle, the media queue, the history backfill, profile photos and
// media re-upload. None of it imports whatsmeow; everything talks to WhatsApp
// through the Socket seam, which internal/ingest/wasocket implements.
package ingest

import (
	"math"
	"math/rand/v2"
	"sync"

	"github.com/zakiego/wa-hub/internal/tz"
)

// Port of src/ingest/pace.ts.
//
// One pace for every request this account makes on its own (the history
// backfill, profile photos, media re-upload), so together they look like a
// person using WhatsApp Web, not a script. Speed doesn't matter; not being
// flagged does.
//
//   - A random gap between requests, never a fixed interval.
//   - A longer break after a random run of requests.
//   - Caps per hour and per day, for the whole account.
//   - Nothing at night (the account's quiet hours), and the morning start
//     drifts a little.
//
// Node's loops relied on nothing awaiting between wait() and sent(). Goroutines
// don't get that, so every loop calls Take, which checks and claims the slot
// under one lock.

const (
	Minute int64 = 60_000
	Hour         = 60 * Minute
	Day          = 24 * Hour
)

// PaceOptions are the knobs of a Pacer. Start from DefaultPace and change
// what a test or an account needs; zero is a real value for every field.
type PaceOptions struct {
	MinGapMs, MaxGapMs int64
	// A break comes after this many requests, picked fresh each time.
	BurstMin, BurstMax     int
	BreakMinMs, BreakMaxMs int64
	PerHour, PerDay        int
	// Quiet hours in the account's zone: from QuietFrom o'clock to QuietUntil o'clock.
	QuietFrom, QuietUntil int
	// The account's IANA zone (ADR 0005).
	Timezone string
	// How far past QuietUntil the morning start may drift.
	MorningJitterMs int64
	// Random returns a number in [0, 1). Nil means math/rand.
	Random func() float64
}

// DefaultPace is DEFAULT_PACE from pace.ts. These constants are what keeps the
// account from looking like a script; don't tune them casually.
func DefaultPace() PaceOptions {
	return PaceOptions{
		MinGapMs:        40_000,
		MaxGapMs:        100_000,
		BurstMin:        15,
		BurstMax:        25,
		BreakMinMs:      10 * Minute,
		BreakMaxMs:      20 * Minute,
		PerHour:         40,
		PerDay:          400,
		QuietFrom:       23,
		QuietUntil:      6,
		Timezone:        "Asia/Makassar",
		MorningJitterMs: 30 * Minute,
	}
}

// Pacer is safe for use from several goroutines.
type Pacer struct {
	mu sync.Mutex
	o  PaceOptions
	// Times of requests in the last day, oldest first.
	log        []int64
	nextAt     int64
	untilBreak int
	// Every request ever recorded, so loops can tell whether another one went in between.
	taken uint64
	// The drifted end of tonight's quiet hours, fixed once per night. 0 is unset.
	morning int64
}

func NewPacer(o PaceOptions) *Pacer {
	if o.Random == nil {
		o.Random = rand.Float64
	}
	p := &Pacer{o: o}
	p.untilBreak = int(p.between(float64(o.BurstMin), float64(o.BurstMax+1)))
	return p
}

// between is Math.floor(min + random() * (max - min)).
func (p *Pacer) between(lo, hi float64) int64 {
	return int64(math.Floor(lo + p.o.Random()*(hi-lo)))
}

// Wait is the milliseconds until the next request may go; 0 means now. It
// claims nothing: a loop that means to send calls Take instead.
func (p *Pacer) Wait(now int64) int64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.wait(now)
}

// Sent records a request made at now and sets the gap (or break) before the next.
func (p *Pacer) Sent(now int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sent(now)
}

// Take checks the pace and, when the slot is free, records a request at now
// in the same step. It returns 0 when the caller may send now (and must), or
// the milliseconds to wait before asking again.
func (p *Pacer) Take(now int64) int64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	w := p.wait(now)
	if w == 0 {
		p.sent(now)
	}
	return w
}

// Taken is the number of requests recorded since the pacer was made.
func (p *Pacer) Taken() uint64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.taken
}

// InLastHour is the number of requests made in the hour before now, for logs and tests.
func (p *Pacer) InLastHour(now int64) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for _, t := range p.log {
		if t > now-Hour {
			n++
		}
	}
	return n
}

func (p *Pacer) wait(now int64) int64 {
	if q := p.quietLeft(now); q > 0 {
		return q
	}
	if p.nextAt > now {
		return p.nextAt - now
	}
	kept := p.log[:0]
	for _, t := range p.log {
		if t > now-Day {
			kept = append(kept, t)
		}
	}
	p.log = kept
	if len(p.log) >= p.o.PerDay {
		if len(p.log) == 0 {
			// PerDay 0: never. JS would read undefined + DAY as NaN; a day is the sane wait.
			return Day
		}
		return p.log[0] + Day - now
	}
	var first int64
	n := 0
	for _, t := range p.log {
		if t > now-Hour {
			if n == 0 {
				first = t
			}
			n++
		}
	}
	if n >= p.o.PerHour {
		if n == 0 {
			return Hour
		}
		return first + Hour - now
	}
	return 0
}

func (p *Pacer) sent(now int64) {
	p.log = append(p.log, now)
	p.taken++
	gap := p.between(float64(p.o.MinGapMs), float64(p.o.MaxGapMs))
	p.untilBreak--
	if p.untilBreak <= 0 {
		gap += p.between(float64(p.o.BreakMinMs), float64(p.o.BreakMaxMs))
		p.untilBreak = int(p.between(float64(p.o.BurstMin), float64(p.o.BurstMax+1)))
	}
	p.nextAt = now + gap
}

func (p *Pacer) quietLeft(now int64) int64 {
	if p.morning != 0 && now < p.morning {
		return p.morning - now
	}
	p.morning = 0
	// An unknown zone can't reach here through the registry, which validates
	// it. Fall back to UTC rather than stop the pace.
	off, _ := tz.OffsetMs(p.o.Timezone, now)
	t := ((now+off)%Day + Day) % Day
	from := int64(p.o.QuietFrom) * Hour
	until := int64(p.o.QuietUntil) * Hour
	var left int64
	inside := false
	if from > until {
		inside = t >= from || t < until
	} else {
		inside = t >= from && t < until
	}
	if inside {
		if t < until {
			left = until - t
		} else {
			left = Day - t + until
		}
	}
	if left == 0 {
		return 0
	}
	p.morning = now + left + p.between(0, float64(p.o.MorningJitterMs))
	return p.morning - now
}
