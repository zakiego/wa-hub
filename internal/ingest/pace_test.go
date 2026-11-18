package ingest

import (
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func iso(s string) int64 {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t.UnixMilli()
}

// 10:00 WITA on 17 Nov 2026.
var morning = iso("2026-11-17T02:00:00Z")

func pace(mut func(*PaceOptions)) *Pacer {
	o := DefaultPace()
	if mut != nil {
		mut(&o)
	}
	return NewPacer(o)
}

// drive runs a pacer the way a loop does, for n requests.
func drive(p *Pacer, start int64, n int) []int64 {
	now := start
	times := make([]int64, 0, n)
	for range n {
		// The loop asks again after every wait, since one limit can follow another.
		for w := p.Take(now); w > 0; w = p.Take(now) {
			now += w
		}
		times = append(times, now)
	}
	return times
}

func gapsOf(times []int64) []int64 {
	out := make([]int64, 0, len(times))
	for i := 1; i < len(times); i++ {
		out = append(out, times[i]-times[i-1])
	}
	return out
}

// Node: "spaces requests by a random 40 to 100 s, never a fixed interval"
func TestPaceSpacesRequestsRandomly(t *testing.T) {
	p := pace(func(o *PaceOptions) { o.BurstMin, o.BurstMax = 1000, 1000 })
	gaps := gapsOf(drive(p, morning, 20))
	seen := map[int64]bool{}
	for _, g := range gaps {
		if g < 40_000 || g >= 100_000 {
			t.Errorf("gap %d", g)
		}
		seen[g] = true
	}
	if len(seen) <= 10 {
		t.Errorf("gaps vary: only %d distinct", len(seen))
	}
}

// Node: "takes a 10 to 20 min break after a run of 15 to 25 requests"
func TestPaceTakesBreaks(t *testing.T) {
	p := pace(nil)
	gaps := gapsOf(drive(p, morning, 60))
	var breaks []int
	for i, g := range gaps {
		if g >= 10*Minute {
			breaks = append(breaks, i)
			if g < 10*Minute+40_000 || g >= 20*Minute+100_000 {
				t.Errorf("break %d", g)
			}
		}
	}
	if len(breaks) < 2 {
		t.Fatalf("at least two breaks in 60 requests, got %d", len(breaks))
	}
	if first := breaks[0] + 1; first < 15 || first > 25 {
		t.Errorf("first break after %d", first)
	}
}

// Node: "never makes more than 40 requests in any hour"
func TestPaceHourCap(t *testing.T) {
	p := pace(func(o *PaceOptions) {
		o.MinGapMs, o.MaxGapMs = 1_000, 2_000
		o.BurstMin, o.BurstMax = 1000, 1000
	})
	times := drive(p, morning, 120)
	for _, at := range times {
		n := 0
		for _, x := range times {
			if x > at-Hour && x <= at {
				n++
			}
		}
		if n > 40 {
			t.Fatalf("%d requests in the hour before %d", n, at)
		}
	}
}

// Node: "never makes more than 400 requests in a day"
func TestPaceDayCap(t *testing.T) {
	p := pace(func(o *PaceOptions) {
		o.MinGapMs, o.MaxGapMs = 1_000, 2_000
		o.BurstMin, o.BurstMax = 1_000_000, 1_000_000
		o.PerHour = 1_000_000
		o.QuietFrom, o.QuietUntil = 0, 0
	})
	times := drive(p, morning, 401)
	if times[400]-times[0] < 24*Hour {
		t.Fatalf("401 requests in %d ms", times[400]-times[0])
	}
}

// Node: "stays quiet from 23:00 to 06:00 WITA, starting again within 30 min of 06:00"
func TestPaceQuietHours(t *testing.T) {
	p := pace(nil)
	late := iso("2026-11-17T15:30:00Z") // 23:30 WITA
	start := late + p.Wait(late)
	six := iso("2026-11-17T22:00:00Z") // 06:00 WITA next day
	if start < six || start >= six+DefaultPace().MorningJitterMs {
		t.Fatalf("starts at %s", time.UnixMilli(start).UTC())
	}
	// Asking again in the night gives the same morning, not a new random one.
	if got := late + 3*Hour + p.Wait(late+3*Hour); got != start {
		t.Errorf("second ask %d, want %d", got, start)
	}
	if w := pace(nil).Wait(morning); w != 0 {
		t.Errorf("10:00 WITA waits %d", w)
	}
}

// Node (policy.test.ts): "is quiet at 23:30 in Jakarta (WIB) while WITA is already past midnight"
func TestPaceQuietInTheAccountZone(t *testing.T) {
	at := iso("2026-11-17T16:30:00Z") // 23:30 WIB, 00:30 WITA
	wib := pace(func(o *PaceOptions) { o.Timezone, o.MorningJitterMs = "Asia/Jakarta", 0 })
	if got := at + wib.Wait(at); got != iso("2026-11-17T23:00:00Z") {
		t.Errorf("WIB starts at %s, want 06:00 WIB", time.UnixMilli(got).UTC())
	}
	wita := pace(func(o *PaceOptions) { o.MorningJitterMs = 0 })
	if got := at + wita.Wait(at); got != iso("2026-11-17T22:00:00Z") {
		t.Errorf("WITA starts at %s, want 06:00 WITA", time.UnixMilli(got).UTC())
	}
}

// Node (policy.test.ts): "takes its own quiet hours, including a window that doesn't cross midnight"
func TestPaceOwnQuietHours(t *testing.T) {
	p := pace(func(o *PaceOptions) { o.Timezone, o.QuietFrom, o.QuietUntil, o.MorningJitterMs = "UTC", 1, 5, 0 })
	if w := p.Wait(iso("2026-11-17T00:59:00Z")); w != 0 {
		t.Errorf("00:59 waits %d", w)
	}
	if w := p.Wait(iso("2026-11-17T03:00:00Z")); w != 2*Hour {
		t.Errorf("03:00 waits %d, want 2 h", w)
	}
	q := pace(func(o *PaceOptions) { o.Timezone, o.QuietFrom, o.QuietUntil = "UTC", 1, 5 })
	if w := q.Wait(iso("2026-11-17T05:00:00Z")); w != 0 {
		t.Errorf("05:00 waits %d", w)
	}
}

// New: three loops sharing one pacer over a simulated day never get two
// free slots inside the minimum gap.
func TestPaceTakeFromThreeGoroutines(t *testing.T) {
	p := pace(nil)
	var clock atomic.Int64
	clock.Store(morning)
	end := morning + Day
	var mu sync.Mutex
	var granted []int64
	var wg sync.WaitGroup
	for range 3 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				now := clock.Load()
				if now >= end {
					return
				}
				w := p.Take(now)
				if w == 0 {
					mu.Lock()
					granted = append(granted, now)
					mu.Unlock()
					continue
				}
				// Move the shared clock forward, never back.
				for {
					cur := clock.Load()
					if cur >= now+w || clock.CompareAndSwap(cur, now+w) {
						break
					}
				}
			}
		}()
	}
	wg.Wait()
	slices.Sort(granted)
	if len(granted) < 100 {
		t.Fatalf("only %d requests in a day", len(granted))
	}
	for i := 1; i < len(granted); i++ {
		if granted[i]-granted[i-1] < 40_000 {
			t.Fatalf("two slots %d ms apart", granted[i]-granted[i-1])
		}
	}
	if len(granted) > 400 {
		t.Fatalf("%d requests in a day", len(granted))
	}
}
