package ingest

import (
	"context"
	"sync"
	"testing"

	"go.mau.fi/whatsmeow/proto/waHistorySync"

	"github.com/zakiego/wa-hub/internal/db"
	"github.com/zakiego/wa-hub/internal/event"
	"github.com/zakiego/wa-hub/internal/store"
	w "github.com/zakiego/wa-hub/internal/watest"
)

type historyCall struct {
	chat, oldestID string
	fromMe         bool
	sentAt         int64
	count          int
}

type backfillHarness struct {
	t     *testing.T
	db    db.DB
	store *store.Store
	bf    *Backfill
	mu    sync.Mutex
	calls []historyCall
	clock int64
	done  sync.WaitGroup
}

// silent is a page the phone never answers.
var silent = []w.Msg{}

// newBackfillHarness is a phone that answers each request with the next page,
// stored through the store on another goroutine, like the real event. A nil
// page is an empty answer; silent is no answer at all.
func newBackfillHarness(t *testing.T, pages [][]w.Msg, online bool) *backfillHarness {
	t.Helper()
	d := w.FreshDB(t, "vorneo")
	h := &backfillHarness{t: t, db: d, store: store.New(d, true, "all"), clock: iso("2026-11-17T02:00:00Z")}
	request := func(_ context.Context, chat, oldestID string, fromMe bool, sentAt int64, count int) error {
		h.mu.Lock()
		h.calls = append(h.calls, historyCall{chat, oldestID, fromMe, sentAt, count})
		h.mu.Unlock()
		if len(pages) == 0 {
			return nil
		}
		page := pages[0]
		pages = pages[1:]
		if page != nil && len(page) == 0 {
			return nil // silent
		}
		h.done.Add(1)
		go func() {
			defer h.done.Done()
			hs := w.History(page, w.HistoryOpts{SyncType: waHistorySync.HistorySync_ON_DEMAND.Enum()})
			for _, p := range w.HistoryPayloads(t, hs) {
				if _, err := h.store.Ingest(bg, event.KindHistory, p, h.clock); err != nil {
					t.Error(err)
				}
			}
			h.bf.Answered()
		}()
		return nil
	}
	h.bf = NewBackfill(BackfillOptions{
		Store: h.store,
		Request: func() HistoryRequest {
			if !online {
				return nil
			}
			return request
		},
		Log:      func(string) {},
		Now:      func() int64 { return h.clock },
		AnswerMs: 50,
	})
	t.Cleanup(h.done.Wait)
	return h
}

func (h *backfillHarness) live(msgs ...w.Msg) {
	h.t.Helper()
	for _, m := range msgs {
		if _, err := h.store.Ingest(bg, event.KindMessage, m.Payload(h.t), h.clock); err != nil {
			h.t.Fatal(err)
		}
	}
}

func (h *backfillHarness) step() string {
	h.t.Helper()
	r, err := h.bf.Step(bg)
	if err != nil {
		h.t.Fatal(err)
	}
	return r
}

func (h *backfillHarness) chat() db.Row {
	r, _ := h.db.Get(bg, "SELECT backfill, backfill_pages, backfill_misses, backfill_at FROM chats")
	return r
}

// Node: "pages back from the oldest stored message until the phone has nothing older"
func TestBackfillPagesBackUntilNothingOlder(t *testing.T) {
	older := []w.Msg{
		w.Text(w.DMPN(false), "halo, masih ada?", w.At("2026-10-01T02:00:00Z")),
		w.Text(w.DMPN(true), "masih", w.At("2026-10-01T02:05:00Z")),
	}
	h := newBackfillHarness(t, [][]w.Msg{older, nil}, true)
	h.live(w.Text(w.DMPN(false), "jadi survei besok", w.At("2026-11-16T02:00:00Z")))

	if r := h.step(); r != "older" {
		t.Fatalf("first step %q", r)
	}
	c := h.calls[0]
	if c.count != 50 || c.chat != w.CustomerPNJID || c.sentAt != w.At("2026-11-16T02:00:00Z")*1000 {
		t.Errorf("first call %+v", c)
	}
	if n, _ := h.db.Get(bg, "SELECT count(*) AS n FROM messages"); db.Int(n, "n") != 3 {
		t.Errorf("%d messages", db.Int(n, "n"))
	}
	// The next request anchors on the oldest message the first page brought.
	if r := h.step(); r != "done" {
		t.Fatalf("second step %q", r)
	}
	if c := h.calls[1]; c.sentAt != w.At("2026-10-01T02:00:00Z")*1000 || c.fromMe {
		t.Errorf("second call %+v", c)
	}
	row := h.chat()
	if db.Str(row, "backfill") != "done" || db.Int(row, "backfill_pages") != 1 {
		t.Errorf("chat %v", row)
	}
	if r := h.step(); r != "idle" || len(h.calls) != 2 {
		t.Errorf("third step %q, %d calls", r, len(h.calls))
	}
}

// Node: "asks under the LID when the chat has one"
func TestBackfillAsksUnderTheLID(t *testing.T) {
	h := newBackfillHarness(t, [][]w.Msg{nil}, true)
	h.live(w.Text(w.DMLID(false, true), "pagi", w.At("2026-11-16T01:00:00Z")))
	h.step()
	if h.calls[0].chat != w.CustomerLIDJID {
		t.Errorf("asked %q", h.calls[0].chat)
	}
}

// Node: "retries a chat the phone didn't answer later, and gives up after three misses"
func TestBackfillRetriesThenGivesUp(t *testing.T) {
	h := newBackfillHarness(t, [][]w.Msg{silent, silent, silent}, true)
	h.live(w.Text(w.DMPN(false), "halo", w.At("2026-11-16T02:00:00Z")))
	want := []string{"missed", "idle"}
	for _, r := range want {
		if got := h.step(); got != r {
			t.Fatalf("step %q, want %q", got, r)
		}
	}
	for range 2 {
		h.clock += 31 * Minute
		if got := h.step(); got != "missed" {
			t.Fatalf("step %q", got)
		}
	}
	row := h.chat()
	if db.Str(row, "backfill") != "done" || db.Int(row, "backfill_misses") != 3 {
		t.Errorf("chat %v", row)
	}
	h.clock += 31 * Minute
	if got := h.step(); got != "idle" {
		t.Errorf("after giving up: %q", got)
	}
}

// Node: "does nothing while the socket is down"
func TestBackfillOffline(t *testing.T) {
	h := newBackfillHarness(t, [][]w.Msg{nil}, false)
	h.live(w.Text(w.DMPN(false), "halo", w.At("2026-11-16T02:00:00Z")))
	if r := h.step(); r != "offline" || len(h.calls) != 0 {
		t.Errorf("%q, %d calls", r, len(h.calls))
	}
}

// Node: "starts with the chat that has the newest message"
func TestBackfillStartsWithTheNewestChat(t *testing.T) {
	h := newBackfillHarness(t, [][]w.Msg{nil, nil}, true)
	h.live(
		w.Text(w.Key{Chat: w.OtherPNJID}, "lama", w.At("2026-11-01T02:00:00Z")),
		w.Text(w.DMPN(false), "baru", w.At("2026-11-16T02:00:00Z")),
	)
	h.step()
	if h.calls[0].chat != w.CustomerPNJID {
		t.Errorf("asked %q first", h.calls[0].chat)
	}
}

// After a request the backfill rests GapMinMs to GapMaxMs before the next,
// so the phone's "Finished syncing" notification comes a few times a day.
func TestBackfillRestsBetweenRequests(t *testing.T) {
	h := newBackfillHarness(t, [][]w.Msg{nil, nil}, true)
	h.bf.o.GapMinMs, h.bf.o.GapMaxMs = 2*Hour, 4*Hour
	h.bf.o.Random = func() float64 { return 0.5 }
	h.live(
		w.Text(w.Key{Chat: w.OtherPNJID}, "lama", w.At("2026-11-01T02:00:00Z")),
		w.Text(w.DMPN(false), "baru", w.At("2026-11-16T02:00:00Z")),
	)
	if r := h.step(); r != "done" {
		t.Fatalf("first: %q", r)
	}
	if got := h.bf.Resting(h.clock); got != 3*Hour {
		t.Fatalf("resting %d", got)
	}
	if got := h.bf.paceWait(); got != 3*Hour {
		t.Errorf("paceWait %d", got)
	}
	h.clock += 3*Hour - 1
	if r := h.step(); r != "resting" || len(h.calls) != 1 {
		t.Fatalf("before the gap: %q, %d calls", r, len(h.calls))
	}
	h.clock++
	if r := h.step(); r != "done" || len(h.calls) != 2 {
		t.Fatalf("after the gap: %q, %d calls", r, len(h.calls))
	}
}

// A restart keeps resting from the last request the chats record.
func TestBackfillResumesTheRestAfterARestart(t *testing.T) {
	h := newBackfillHarness(t, [][]w.Msg{nil}, true)
	h.live(w.Text(w.DMPN(false), "halo", w.At("2026-11-16T02:00:00Z")))
	h.step()
	h.clock += Hour

	again := NewBackfill(BackfillOptions{
		Store: h.store, Request: h.bf.o.Request, Log: func(string) {}, Now: func() int64 { return h.clock },
		GapMinMs: 2 * Hour, GapMaxMs: 2*Hour + 1, Random: func() float64 { return 0 },
	})
	again.Resume(bg)
	if got := again.Resting(h.clock); got != Hour {
		t.Errorf("resting %d after a restart, want %d", got, Hour)
	}
}

// Without a gap (tests, or the gap turned off) nothing rests.
func TestBackfillWithoutAGapNeverRests(t *testing.T) {
	h := newBackfillHarness(t, [][]w.Msg{nil}, true)
	h.live(w.Text(w.DMPN(false), "halo", w.At("2026-11-16T02:00:00Z")))
	h.bf.Resume(bg)
	h.step()
	if got := h.bf.Resting(h.clock); got != 0 {
		t.Errorf("resting %d", got)
	}
}
