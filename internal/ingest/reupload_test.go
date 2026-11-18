package ingest

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/zakiego/wa-hub/internal/db"
)

type reuploadLoop struct {
	r      *Reupload
	mu     sync.Mutex
	asked  [][]byte
	queued int
	clock  *int64
}

type loopOpts struct {
	answer  ReuploadRequest
	offline bool
	clock   *int64
	pacer   *Pacer
}

func newReuploadLoop(d db.DB, o loopOpts) *reuploadLoop {
	if o.clock == nil {
		c := morning
		o.clock = &c
	}
	if o.pacer == nil {
		o.pacer = pace(func(p *PaceOptions) { p.Random = func() float64 { return 0.5 } })
	}
	if o.answer == nil {
		o.answer = func(_ context.Context, src []byte) ([]byte, error) { return src, nil }
	}
	l := &reuploadLoop{clock: o.clock}
	request := func(ctx context.Context, src []byte) ([]byte, error) {
		l.mu.Lock()
		l.asked = append(l.asked, src)
		l.mu.Unlock()
		return o.answer(ctx, src)
	}
	l.r = NewReupload(ReuploadOptions{
		DB: d, Pacer: o.pacer,
		Request: func() ReuploadRequest {
			if o.offline {
				return nil
			}
			return request
		},
		OnQueued:  func() { l.queued++ },
		Log:       func(string) {},
		Now:       func() int64 { return *o.clock },
		TimeoutMs: 50,
	})
	return l
}

func (l *reuploadLoop) step(t *testing.T) (string, int64) {
	t.Helper()
	r, wait, err := l.r.Step(bg)
	if err != nil {
		t.Fatal(err)
	}
	return r, wait
}

// expiredPair is two history photos whose links have expired.
func expiredPair(t *testing.T) *mediaHarness {
	t.Helper()
	h := newMediaHarness(t, func([]byte) ([]byte, error) { return nil, cdnError(403) }, true)
	h.history()
	h.runOnce(morning)
	h.runOnce(morning)
	return h
}

func (h *mediaHarness) reuploadRows() []db.Row {
	h.t.Helper()
	rs, err := h.db.All(bg, "SELECT id, status, error, source, reupload_tries, reupload_next_at, attempts FROM media ORDER BY id")
	if err != nil {
		h.t.Fatal(err)
	}
	return rs
}

/* ---------------------------------------------------------- MediaReupload (reupload.test.ts) */

// Node: "asks for the newest first and puts the fresh copy back in the media queue"
func TestReuploadNewestFirstAndQueued(t *testing.T) {
	h := expiredPair(t)
	fresh := func(_ context.Context, src []byte) ([]byte, error) {
		s, err := ParseSource(src)
		if err != nil {
			return nil, err
		}
		s.DirectPath = "/v/fresh.enc"
		return s.JSON(), nil
	}
	l := newReuploadLoop(h.db, loopOpts{answer: fresh})
	r, wait := l.step(t)
	if r != "queued" || wait <= 0 || l.queued != 1 {
		t.Fatalf("%q wait %d queued %d", r, wait, l.queued)
	}
	asked, _ := ParseSource(l.asked[0])
	newest, _ := h.db.Get(bg, "SELECT wa_message_id FROM messages WHERE body = 'Lebih baru'")
	if asked.ID != db.Str(newest, "wa_message_id") {
		t.Errorf("asked for %s first", asked.ID)
	}
	rows := h.reuploadRows()
	newer := rows[1]
	if db.Str(newer, "status") != "pending" || db.Int(newer, "reupload_tries") != 1 || newer["error"] != nil {
		t.Errorf("newer %v", newer)
	}
	saved, err := ParseSource([]byte(db.Str(newer, "source")))
	if err != nil || saved.DirectPath != "/v/fresh.enc" {
		t.Errorf("saved %+v %v", saved, err)
	}
	if db.Str(rows[0], "status") != "expired" {
		t.Error("the older one waits its turn")
	}
}

// Node: "downloads and stores the photo once the phone has re-uploaded it"
func TestReuploadThenDownloadStores(t *testing.T) {
	calls := 0
	h := newMediaHarness(t, func([]byte) ([]byte, error) {
		calls++
		if calls <= 2 {
			return nil, cdnError(403)
		}
		return jpeg, nil
	}, true)
	h.history()
	h.runOnce(morning)
	h.runOnce(morning)
	newReuploadLoop(h.db, loopOpts{}).step(t)
	h.runOnce(morning)
	if s := db.Str(h.reuploadRows()[1], "status"); s != "stored" || len(h.objects.puts) != 1 {
		t.Errorf("status %q, puts %v", s, h.objects.puts)
	}
}

// Node: "makes a placeholder when the phone no longer has the file"
func TestReuploadPhoneNoLongerHasIt(t *testing.T) {
	for name, gone := range map[string]error{
		"refused": fmt.Errorf("media retry: %w (NOT_FOUND)", ErrPhoneRefused),
		"404":     &StatusError{Status: 404, Msg: "not found"},
	} {
		t.Run(name, func(t *testing.T) {
			h := expiredPair(t)
			l := newReuploadLoop(h.db, loopOpts{answer: func(context.Context, []byte) ([]byte, error) { return nil, gone }})
			if r, _ := l.step(t); r != "gone" {
				t.Fatalf("%q", r)
			}
			newer := h.reuploadRows()[1]
			if db.Str(newer, "status") != "placeholder" || newer["source"] != nil || !strings.Contains(db.Str(newer, "error"), "phone no longer has it") {
				t.Errorf("newer %v", newer)
			}
		})
	}
}

// Node: "asks again later when the phone doesn't answer, and gives up after MAX_REUPLOADS"
func TestReuploadUnansweredThenGivesUp(t *testing.T) {
	h := expiredPair(t)
	silent := func(ctx context.Context, _ []byte) ([]byte, error) { <-ctx.Done(); return nil, ctx.Err() }
	clock := morning
	l := newReuploadLoop(h.db, loopOpts{answer: silent, clock: &clock, pacer: pace(func(p *PaceOptions) {
		p.Random = func() float64 { return 0.5 }
		p.MinGapMs, p.MaxGapMs = 0, 1
	})})
	if r, _ := l.step(t); r != "unanswered" {
		t.Fatalf("%q", r)
	}
	newer := h.reuploadRows()[1]
	if db.Str(newer, "status") != "expired" || db.Int(newer, "reupload_next_at") != morning+ReuploadRetryMs || !strings.Contains(db.Str(newer, "error"), "no answer from the phone") {
		t.Fatalf("newer %v", newer)
	}
	// The older one is due now, so it's next while the newer one waits.
	if r, _ := l.step(t); r != "unanswered" {
		t.Fatalf("%q", r)
	}
	for i := 1; i < MaxReuploads; i++ {
		clock += ReuploadRetryMs + 1
		l.step(t)
		l.step(t)
	}
	newer = h.reuploadRows()[1]
	if db.Str(newer, "status") != "placeholder" || !strings.Contains(db.Str(newer, "error"), fmt.Sprintf("didn't answer %dx", MaxReuploads)) {
		t.Errorf("newer %v", newer)
	}
}

// Node: "pauses everything for hours on rate-overlimit"
func TestReuploadRateOverlimit(t *testing.T) {
	h := expiredPair(t)
	l := newReuploadLoop(h.db, loopOpts{answer: func(context.Context, []byte) ([]byte, error) {
		return nil, &StatusError{Status: 429, Msg: "rate-overlimit"}
	}})
	r, wait := l.step(t)
	if r != "limited" || wait < ReuploadLimitedMs-1 {
		t.Fatalf("%q %d", r, wait)
	}
	if r, _ := l.step(t); r != "limited" || len(l.asked) != 1 {
		t.Errorf("%q, asked %d", r, len(l.asked))
	}
}

// Node: "asks nothing while offline, at night, or with nothing expired"
func TestReuploadOfflineNightOrNothing(t *testing.T) {
	h := expiredPair(t)
	if r, wait := newReuploadLoop(h.db, loopOpts{offline: true}).step(t); r != "offline" || wait != ReuploadIdleMs {
		t.Errorf("offline: %q %d", r, wait)
	}
	// 01:00 WITA is inside the quiet hours.
	night := iso("2026-11-17T17:00:00Z")
	l := newReuploadLoop(h.db, loopOpts{clock: &night})
	if r, _ := l.step(t); r != "paced" || len(l.asked) != 0 {
		t.Errorf("night: %q, asked %d", r, len(l.asked))
	}
	empty := newMediaHarness(t, func([]byte) ([]byte, error) { return jpeg, nil }, true)
	if r, _ := newReuploadLoop(empty.db, loopOpts{}).step(t); r != "idle" {
		t.Errorf("empty: %q", r)
	}
}

// Node: "shares one pace with the other loops"
func TestReuploadSharesThePace(t *testing.T) {
	h := expiredPair(t)
	p := pace(func(o *PaceOptions) { o.Random = func() float64 { return 0.5 } })
	p.Sent(morning)
	l := newReuploadLoop(h.db, loopOpts{pacer: p})
	if r, _ := l.step(t); r != "paced" || len(l.asked) != 0 {
		t.Errorf("%q, asked %d", r, len(l.asked))
	}
}
