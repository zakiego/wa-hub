package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zakiego/wa-hub/internal/db"
	"github.com/zakiego/wa-hub/internal/event"
	"github.com/zakiego/wa-hub/internal/ingest"
	w "github.com/zakiego/wa-hub/internal/watest"
)

// fakeSocket is paired and dials nothing. Connect hands its emit to the test.
type fakeSocket struct {
	emit      func(ingest.SocketEvent)
	connected chan func(ingest.SocketEvent)
}

func (s *fakeSocket) Paired() bool { return true }
func (s *fakeSocket) Connect(context.Context) error {
	s.connected <- s.emit
	return nil
}
func (s *fakeSocket) Close()               {}
func (s *fakeSocket) Me() (string, string) { return w.MeJID, "" }
func (s *fakeSocket) PairCode(context.Context, string) (string, error) {
	return "", errors.New("never")
}
func (s *fakeSocket) ClearDevice(context.Context) error { return nil }
func (s *fakeSocket) RequestHistory(context.Context, string, string, bool, int64, int) error {
	return errors.New("offline in tests")
}
func (s *fakeSocket) PictureURL(context.Context, string) (string, error) { return "", nil }
func (s *fakeSocket) Download(context.Context, []byte) ([]byte, error) {
	return nil, ingest.ErrOffline
}
func (s *fakeSocket) RequestReupload(context.Context, []byte) ([]byte, error) {
	return nil, errors.New("never")
}

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *syncBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

type harness struct {
	dir       string
	out       *syncBuf
	vars      map[string]string
	connected chan func(ingest.SocketEvent)
	done      chan int
	cancel    context.CancelFunc
}

func newHarness(t *testing.T, vars map[string]string) *harness {
	t.Helper()
	dir := t.TempDir()
	reg := filepath.Join(dir, "accounts.json")
	if err := os.WriteFile(reg, []byte(`{"accounts":[{"id":"vorneo","label":"Vorneo"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	h := &harness{dir: dir, out: &syncBuf{}, connected: make(chan func(ingest.SocketEvent), 1), done: make(chan int, 1),
		vars: map[string]string{"WA_HUB_ACCOUNTS": reg, "DATA_DIR": dir, "ACCOUNT_ID": "vorneo",
			// Keep the background loops quiet: they'd only find the socket offline.
			"WA_AVATARS": "off", "WA_REUPLOAD": "off"}}
	for k, v := range vars {
		h.vars[k] = v
	}
	return h
}

func (h *harness) start(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	h.cancel = cancel
	go func() {
		h.done <- run(ctx, env{
			getenv: func(k string) string { return h.vars[k] },
			cwd:    h.dir,
			out:    h.out,
			newSocket: func(emit func(ingest.SocketEvent)) (ingest.Socket, error) {
				return &fakeSocket{emit: emit, connected: h.connected}, nil
			},
			afterFunc: func(int64, func()) {},
		})
	}()
}

func (h *harness) stop(t *testing.T) int {
	t.Helper()
	h.cancel()
	select {
	case code := <-h.done:
		return code
	case <-time.After(20 * time.Second):
		t.Fatal("run did not return after the stop signal")
		return -1
	}
}

func (h *harness) db(t *testing.T) db.DB {
	t.Helper()
	d, err := db.Open(context.Background(), db.FileConfig(filepath.Join(h.dir, "vorneo", "inbox.db")), "vorneo", "Vorneo")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

func text(t *testing.T, body string, i int) ingest.SocketEvent {
	m := w.Text(w.DMPN(false), body, w.At("2026-11-13T01:00:00Z")+int64(i))
	return ingest.SocketEvent{Type: ingest.EventArchive, Kind: event.KindMessage, Payload: m.Payload(t)}
}

// Node (store.test.ts): "events fired without waiting apply one at a time, in arrival order"
// Two goroutines queue at once; raw_events holds them in the order they were queued.
func TestEventsApplyInArrivalOrder(t *testing.T) {
	h := newHarness(t, nil)
	h.start(t)
	emit := <-h.connected
	emit(ingest.SocketEvent{Type: ingest.EventOpen})
	var mu sync.Mutex
	var order []string
	var wg sync.WaitGroup
	for g := range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 25 {
				body := fmt.Sprintf("g%d-%02d", g, i)
				ev := text(t, body, g*100+i)
				mu.Lock()
				order = append(order, body)
				emit(ev)
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if code := h.stop(t); code != 0 {
		t.Fatalf("exit %d\n%s", code, h.out.String())
	}
	rows, err := h.db(t).All(context.Background(), "SELECT payload, processed_at FROM raw_events WHERE kind = ? ORDER BY id", event.KindMessage)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != len(order) {
		t.Fatalf("%d raw events, %d queued", len(rows), len(order))
	}
	for i, r := range rows {
		_, m, err := event.DecodeMessage([]byte(db.Str(r, "payload")))
		if err != nil {
			t.Fatal(err)
		}
		if got := m.GetConversation(); got != order[i] {
			t.Fatalf("raw event %d is %q, queued %q", i, got, order[i])
		}
		if r["processed_at"] == nil {
			t.Errorf("raw event %d not applied", i)
		}
	}
}

// A stop signal drains what is queued, then exits 0.
func TestStopDrainsTheQueue(t *testing.T) {
	h := newHarness(t, nil)
	h.start(t)
	emit := <-h.connected
	emit(ingest.SocketEvent{Type: ingest.EventOpen})
	for i := range 40 {
		emit(text(t, fmt.Sprintf("m%02d", i), i))
	}
	if code := h.stop(t); code != 0 {
		t.Fatalf("exit %d", code)
	}
	r, err := h.db(t).Get(context.Background(), "SELECT count(*) AS n FROM messages")
	if err != nil {
		t.Fatal(err)
	}
	if n := db.Int(r, "n"); n != 40 {
		t.Errorf("%d messages after the stop", n)
	}
	out := h.out.String()
	for _, want := range []string{"[ingest:vorneo] database: ", "media policy: all; groups: true", "[ingest] connected as", "[ingest] stopping"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

// New: an event recorded raw before a stop but never applied is applied on
// the next start.
func TestStartAppliesEventsLeftFromTheLastStop(t *testing.T) {
	h := newHarness(t, nil)
	d := h.db(t)
	if _, err := d.Run(context.Background(), "INSERT INTO raw_events (kind, received_at, payload) VALUES (?, ?, ?)", event.KindMessage, w.At("2026-11-13T01:00:00Z"), string(text(t, "left", 0).Payload)); err != nil {
		t.Fatal(err)
	}
	h.start(t)
	<-h.connected
	deadline := time.Now().Add(10 * time.Second)
	for {
		r, err := d.Get(context.Background(), "SELECT count(*) AS n FROM messages")
		if err != nil {
			t.Fatal(err)
		}
		if db.Int(r, "n") == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the left event was not applied:\n%s", h.out.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	h.stop(t)
	if out := h.out.String(); !strings.Contains(out, "[ingest] applied 1 events left from the last stop (0 failed)") {
		t.Errorf("output:\n%s", out)
	}
}

func TestBackfillOffStartsNoBackfill(t *testing.T) {
	h := newHarness(t, map[string]string{"WA_BACKFILL": "off"})
	h.start(t)
	<-h.connected
	h.stop(t)
	if out := h.out.String(); !strings.Contains(out, "[ingest] backfill: off; avatars: off; reupload: off") {
		t.Errorf("output:\n%s", out)
	}
	on := newHarness(t, nil)
	on.start(t)
	<-on.connected
	on.stop(t)
	if out := on.out.String(); !strings.Contains(out, "[ingest] backfill: on;") {
		t.Errorf("output:\n%s", out)
	}
}

func TestMissingAccountIDExits(t *testing.T) {
	h := newHarness(t, map[string]string{"ACCOUNT_ID": ""})
	code := run(context.Background(), env{getenv: func(k string) string { return h.vars[k] }, cwd: h.dir, out: h.out,
		newSocket: func(func(ingest.SocketEvent)) (ingest.Socket, error) { t.Fatal("made a socket"); return nil, nil }})
	if code == 0 {
		t.Fatal("exit 0 without ACCOUNT_ID")
	}
	if out := h.out.String(); !strings.Contains(out, "[ingest] ") || !strings.Contains(strings.ToLower(out), "account") {
		t.Errorf("output: %s", out)
	}
}

// The quiet timer asks for history_idle only while the sync still runs, and
// only for the newest chunk.
func TestHistoryQuietTimer(t *testing.T) {
	d := w.FreshDB(t, "vorneo")
	var timers []func()
	var got []ingest.SocketEvent
	q := &historyQuiet{db: d, afterFunc: func(_ int64, fn func()) { timers = append(timers, fn) }, log: func(string, ...any) {}}
	emit := q.watch(func(ev ingest.SocketEvent) { got = append(got, ev) })
	hist := ingest.SocketEvent{Type: ingest.EventArchive, Kind: event.KindHistory}
	emit(hist)
	emit(hist)
	emit(ingest.SocketEvent{Type: ingest.EventArchive, Kind: event.KindHistory, OnDemand: true}) // no timer
	if len(timers) != 2 {
		t.Fatalf("%d timers", len(timers))
	}
	if _, err := d.Run(context.Background(), "UPDATE accounts SET history_sync = 'running'"); err != nil {
		t.Fatal(err)
	}
	got = nil
	timers[0]() // superseded by the second chunk
	if len(got) != 0 {
		t.Fatalf("an old timer fired: %v", got)
	}
	timers[1]()
	if len(got) != 1 || got[0].Type != ingest.EventHistoryIdle {
		t.Fatalf("got %v", got)
	}
	if _, err := d.Run(context.Background(), "UPDATE accounts SET history_sync = 'done'"); err != nil {
		t.Fatal(err)
	}
	got = nil
	timers[1]()
	if len(got) != 0 {
		t.Errorf("fired for a finished sync: %v", got)
	}
}
