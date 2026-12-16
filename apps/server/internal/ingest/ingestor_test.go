package ingest

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/proto/waHistorySync"

	"github.com/zakiego/wa-hub/internal/db"
	"github.com/zakiego/wa-hub/internal/event"
	"github.com/zakiego/wa-hub/internal/pairing"
	"github.com/zakiego/wa-hub/internal/store"
	w "github.com/zakiego/wa-hub/internal/watest"
)

var bg = context.Background()

// fakeSocket is a Socket that never dials anything.
type fakeSocket struct {
	mu        sync.Mutex
	emit      func(SocketEvent)
	paired    bool
	closed    int
	connected int
	codes     []string
	cleared   int
	history   [][]any
	pictures  []string
	pictureFn func(jid string) (string, error)
	download  func(source []byte) ([]byte, error)
	reupload  func(source []byte) ([]byte, error)
	sendFn    func(chat, body string) (string, error)
	texts     [][2]string
	dialErr   error
	pairErr   error
}

func (s *fakeSocket) Paired() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.paired }
func (s *fakeSocket) Connect(context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.connected++
	return s.dialErr
}
func (s *fakeSocket) Close() { s.mu.Lock(); defer s.mu.Unlock(); s.closed++ }
func (s *fakeSocket) Me() (string, string) {
	return "6280000000001:7@s.whatsapp.net", "190000000000001:7@lid"
}
func (s *fakeSocket) PairCode(_ context.Context, phone string) (string, error) {
	s.codes = append(s.codes, phone)
	if s.pairErr != nil {
		return "", s.pairErr
	}
	return "ABCD-EFGH", nil
}
func (s *fakeSocket) ClearDevice(context.Context) error { s.cleared++; return nil }
func (s *fakeSocket) RequestHistory(_ context.Context, chat, oldest string, fromMe bool, sentAt int64, count int) error {
	s.history = append(s.history, []any{chat, oldest, fromMe, sentAt, count})
	return nil
}
func (s *fakeSocket) PictureURL(_ context.Context, jid string) (string, error) {
	s.pictures = append(s.pictures, jid)
	if s.pictureFn != nil {
		return s.pictureFn(jid)
	}
	return "https://pps.whatsapp.net/x.jpg", nil
}
func (s *fakeSocket) Download(_ context.Context, src []byte) ([]byte, error) {
	if s.download == nil {
		return nil, errors.New("no download")
	}
	return s.download(src)
}
func (s *fakeSocket) RequestReupload(_ context.Context, src []byte) ([]byte, error) {
	if s.reupload == nil {
		return nil, errors.New("no reupload")
	}
	return s.reupload(src)
}
func (s *fakeSocket) SendText(_ context.Context, chat, body string) (string, error) {
	s.mu.Lock()
	s.texts = append(s.texts, [2]string{chat, body})
	n := len(s.texts)
	fn := s.sendFn
	s.mu.Unlock()
	if fn != nil {
		return fn(chat, body)
	}
	return fmt.Sprintf("3EB0SENT%04d", n), nil
}

type timer struct {
	ms int64
	fn func()
}

type counter struct {
	mu            sync.Mutex
	woke, answers int
}

func (c *counter) Wake()     { c.mu.Lock(); c.woke++; c.mu.Unlock() }
func (c *counter) Answered() { c.mu.Lock(); c.answers++; c.mu.Unlock() }

type harness struct {
	t        *testing.T
	db       db.DB
	ing      *Ingestor
	media    *counter
	backfill *counter
	sockets  []*fakeSocket
	timers   []timer
	logs     []string
	clock    int64
	store    IngestStore
}

type harnessOpts struct {
	unpaired   bool
	pairNumber *string
	store      func(IngestStore) IngestStore
	// dialErr is what the nth socket's Connect returns (n from 0).
	dialErr func(n int) error
	// pairs wires the dashboard's pair requests (internal/pairing).
	pairs bool
}

func newHarness(t *testing.T, o harnessOpts) *harness {
	t.Helper()
	d := w.FreshDB(t, "vorneo")
	h := &harness{t: t, db: d, media: &counter{}, backfill: &counter{}, clock: iso("2026-11-13T02:00:00Z")}
	h.store = store.New(d, true, "all")
	if o.store != nil {
		h.store = o.store(h.store)
	}
	pair := "6280000000001"
	if o.pairNumber != nil {
		pair = *o.pairNumber
	}
	var pairs PairQueue
	if o.pairs {
		pairs = pairing.Queue{DB: d}
	}
	h.ing = NewIngestor(Deps{
		Pairs:    pairs,
		Store:    h.store,
		Media:    h.media,
		Backfill: h.backfill,
		NewSocket: func(emit func(SocketEvent)) (Socket, error) {
			s := &fakeSocket{emit: emit, paired: !o.unpaired}
			if o.dialErr != nil {
				s.dialErr = o.dialErr(len(h.sockets))
			}
			h.sockets = append(h.sockets, s)
			return s, nil
		},
		PairNumber: pair,
		Log:        func(m string) { h.logs = append(h.logs, m) },
		Now:        func() int64 { return h.clock },
		AfterFunc:  func(ms int64, fn func()) { h.timers = append(h.timers, timer{ms, fn}) },
		Backoff:    NewBackoff(func() float64 { return 0.5 }),
	})
	return h
}

func (h *harness) last() *fakeSocket { return h.sockets[len(h.sockets)-1] }

// send queues ev from the newest socket and applies everything queued, on
// the test's goroutine.
func (h *harness) send(ev SocketEvent) {
	h.sendFrom(h.last(), ev)
}

func (h *harness) sendFrom(s *fakeSocket, ev SocketEvent) {
	h.t.Helper()
	s.emit(ev)
	h.settle()
}

// settle handles every queued event, lifecycle events before archive ones.
func (h *harness) settle() {
	for {
		select {
		case ev := <-h.ing.life:
			h.ing.handle(bg, ev)
			continue
		default:
		}
		select {
		case ev := <-h.ing.queue:
			h.ing.handle(bg, ev)
		default:
			return
		}
	}
}

func (h *harness) connect() {
	h.t.Helper()
	if err := h.ing.Connect(bg); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) close(code int) { h.send(SocketEvent{Type: EventClosed, Code: code}) }

func (h *harness) health() db.Row {
	h.t.Helper()
	r, err := h.db.Get(bg, "SELECT socket, detail, heartbeat_at FROM health")
	if err != nil {
		h.t.Fatal(err)
	}
	return r
}

func (h *harness) count(q string) int64 {
	h.t.Helper()
	r, err := h.db.Get(bg, q)
	if err != nil {
		h.t.Fatal(err)
	}
	return db.Int(r, "n")
}

func archive(t *testing.T, m w.Msg) SocketEvent {
	return SocketEvent{Type: EventArchive, Kind: event.KindMessage, Payload: m.Payload(t)}
}

func (h *harness) state() string { s, _ := h.ing.State(); return s }

/* --------------------------------------------- socket lifecycle (ingestor.test.ts) */

// Node: "records open, stores events and wakes the media queue"
func TestIngestorRecordsOpenAndStoresEvents(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	h.connect()
	h.send(SocketEvent{Type: EventOpen})
	if s := db.Str(h.health(), "socket"); s != "open" {
		t.Fatalf("socket %q", s)
	}
	h.send(archive(t, w.Image(w.DMPN(false), "Foto", w.At("2026-11-13T01:00:00Z"))))
	if h.media.woke != 1 {
		t.Errorf("media woke %d times", h.media.woke)
	}
	acct, _ := h.db.Get(bg, "SELECT me_wa_id, me_lid, source FROM accounts")
	if db.Str(acct, "me_wa_id") != "6280000000001" || db.Str(acct, "me_lid") != "190000000000001" {
		t.Errorf("me %v", acct)
	}
	if db.Str(acct, "source") != "whatsmeow" {
		t.Errorf("source %q", db.Str(acct, "source"))
	}
	if !strings.Contains(strings.Join(h.logs, "\n"), "[ingest] connected as 6280000000001:7@s.whatsapp.net") {
		t.Errorf("logs %v", h.logs)
	}
}

// Node: "hands the backfill a requester only while open, and tells it when an on-demand page is stored"
func TestIngestorHistoryRequestOnlyWhileOpen(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	h.connect()
	if h.ing.HistoryRequest() != nil {
		t.Fatal("a requester before open")
	}
	h.send(SocketEvent{Type: EventOpen})
	if h.backfill.woke != 1 {
		t.Errorf("backfill woke %d", h.backfill.woke)
	}
	if err := h.ing.HistoryRequest()(bg, "x@lid", "A", false, 1, 50); err != nil {
		t.Fatal(err)
	}
	if len(h.last().history) != 1 {
		t.Fatalf("asked %v", h.last().history)
	}

	recent := w.History([]w.Msg{w.Text(w.DMPN(false), "lama", w.At("2026-10-01T01:00:00Z"))}, w.HistoryOpts{})
	for _, p := range w.HistoryPayloads(t, recent) {
		h.send(SocketEvent{Type: EventArchive, Kind: event.KindHistory, Payload: p})
	}
	if h.backfill.answers != 0 {
		t.Errorf("answered on a recent chunk")
	}
	onDemand := w.History([]w.Msg{w.Text(w.DMPN(false), "lebih lama", w.At("2026-09-01T01:00:00Z"))},
		w.HistoryOpts{SyncType: waHistorySync.HistorySync_ON_DEMAND.Enum()})
	for _, p := range w.HistoryPayloads(t, onDemand) {
		h.send(SocketEvent{Type: EventArchive, Kind: event.KindHistory, Payload: p, OnDemand: true})
	}
	if h.backfill.answers != 1 {
		t.Errorf("answered %d", h.backfill.answers)
	}

	h.close(428)
	if h.ing.HistoryRequest() != nil {
		t.Error("a requester after close")
	}
}

// Node: "hands the photo loop a preview-size lookup only while open"
// The preview size and the 30 s limit now live in wasocket.PictureURL.
func TestIngestorPictureRequestOnlyWhileOpen(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	h.connect()
	if h.ing.PictureRequest() != nil {
		t.Fatal("a lookup before open")
	}
	h.send(SocketEvent{Type: EventOpen})
	url, err := h.ing.PictureRequest()(bg, "190000000000101@lid")
	if err != nil || url != "https://pps.whatsapp.net/x.jpg" {
		t.Fatalf("%q %v", url, err)
	}
	if got := h.last().pictures; len(got) != 1 || got[0] != "190000000000101@lid" {
		t.Errorf("asked %v", got)
	}
	if h.ing.ReuploadRequest() == nil {
		t.Error("no re-upload request while open")
	}
	h.close(428)
	if h.ing.PictureRequest() != nil || h.ing.ReuploadRequest() != nil {
		t.Error("a request after close")
	}
	if _, err := h.ing.Download(bg, nil); !errors.Is(err, ErrOffline) {
		t.Errorf("download while down: %v", err)
	}
}

// Node: "parks on <code> and never redials", once per park code.
func TestIngestorParksOnCode(t *testing.T) {
	for _, code := range []int{401, 403, 405, 440, 463} {
		t.Run(ParkCodes[code], func(t *testing.T) {
			h := newHarness(t, harnessOpts{})
			h.connect()
			h.send(SocketEvent{Type: EventOpen})
			old := h.last()
			h.close(code)
			if h.state() != "parked" {
				t.Fatalf("state %q", h.state())
			}
			hl := h.health()
			if db.Str(hl, "socket") != "parked" || db.Str(hl, "detail") != ParkCodes[code] {
				t.Errorf("health %v", hl)
			}
			if len(h.timers) != 0 {
				t.Errorf("%d redial timers", len(h.timers))
			}
			if old.closed != 1 {
				t.Errorf("socket closed %d times", old.closed)
			}
			if !strings.Contains(strings.Join(h.logs, "\n"), "PARKED: "+ParkCodes[code]) {
				t.Errorf("logs %v", h.logs)
			}
			// Lifecycle events from the old socket after parking are ignored.
			h.sendFrom(old, SocketEvent{Type: EventOpen})
			if h.state() != "parked" {
				t.Errorf("state %q after a late open", h.state())
			}
			// Unlike Node, a late archive event (a message whatsmeow had already
			// received) is still stored: that talks to nobody (review 2, finding 3).
			h.sendFrom(old, archive(t, w.Text(w.DMPN(false), "late", w.At("2026-11-13T01:00:00Z"))))
			if n := h.count("SELECT count(*) AS n FROM messages"); n != 1 {
				t.Errorf("%d messages", n)
			}
			// And a Connect while parked dials nothing.
			h.connect()
			if len(h.sockets) != 1 {
				t.Errorf("dialed again while parked")
			}
		})
	}
}

// Node: "redials with backoff on an ordinary close"
func TestIngestorRedialsWithBackoff(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	h.connect()
	h.close(428)
	if h.state() != "closed" {
		t.Fatalf("state %q", h.state())
	}
	if len(h.timers) != 1 || h.timers[0].ms != BaseMs {
		t.Fatalf("timers %v", h.timers)
	}
	if d := db.Str(h.health(), "detail"); !strings.Contains(d, "closed (428); reconnecting in 5 s") {
		t.Errorf("detail %q", d)
	}
	h.timers[0].fn()
	if len(h.sockets) != 2 || h.sockets[1].connected != 1 {
		t.Fatalf("sockets %d", len(h.sockets))
	}
	// The closed socket's late events go nowhere.
	h.sendFrom(h.sockets[0], SocketEvent{Type: EventOpen})
	if h.state() == "open" {
		t.Error("an old socket opened the ingestor")
	}
}

// Node: "asks for a pairing code once per socket, and parks after repeated failed pairings"
func TestIngestorPairingCodeOnceThenPark(t *testing.T) {
	h := newHarness(t, harnessOpts{unpaired: true})
	h.connect()
	h.send(SocketEvent{Type: EventPairingReady})
	h.send(SocketEvent{Type: EventPairingReady})
	if got := h.sockets[0].codes; len(got) != 1 || got[0] != "6280000000001" {
		t.Fatalf("codes %v", got)
	}
	if !strings.Contains(strings.Join(h.logs, "\n"), "[ingest] PAIRING CODE for 62…0001: ABCD-EFGH") {
		t.Errorf("logs %v", h.logs)
	}
	cleared := 0
	for i := 0; i <= MaxPairingAttempts; i++ {
		s := h.last()
		if i%2 == 0 {
			h.close(0) // the server closes when the codes run out
		} else {
			h.send(SocketEvent{Type: EventPairFailed, Reason: "bad code"})
		}
		cleared += s.cleared
		if h.state() == "parked" {
			break
		}
		h.timers[len(h.timers)-1].fn()
	}
	if h.state() != "parked" {
		t.Fatalf("state %q", h.state())
	}
	if cleared != MaxPairingAttempts {
		t.Errorf("cleared %d", cleared)
	}
}

// Node: "parks instead of showing a QR when no pair number is set"
// Go parks before dialing at all.
func TestIngestorParksWithoutPairNumber(t *testing.T) {
	none := ""
	h := newHarness(t, harnessOpts{unpaired: true, pairNumber: &none})
	h.connect()
	if h.state() != "parked" {
		t.Fatalf("state %q", h.state())
	}
	if h.sockets[0].connected != 0 {
		t.Error("dialed while unpaired with no pair number")
	}
	if d := db.Str(h.health(), "detail"); !strings.Contains(d, "WA_PAIR_NUMBER") {
		t.Errorf("detail %q", d)
	}
	if !strings.Contains(strings.Join(h.logs, "\n"), "[ingest] PARKED: "+notPairedReason+". See docs/deploy.md, runbook 6.") {
		t.Errorf("logs %v", h.logs)
	}
}

// Node: "never writes a heartbeat on start; the timer's beat writes one"
func TestIngestorHeartbeatNotOnStart(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	h.connect()
	if r, _ := h.db.Get(bg, "SELECT heartbeat_at FROM health"); r != nil {
		t.Fatalf("health on start: %v", r)
	}
	h.ing.Heartbeat(bg)
	if db.Int(h.health(), "heartbeat_at") == 0 {
		t.Error("no heartbeat")
	}
}

// New: whatsmeow deletes the device store on a logout before the event
// reaches the ingestor, so an unpaired socket closing with 401 still parks.
func TestIngestorLogoutParksEvenOnceUnpaired(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	h.connect()
	h.send(SocketEvent{Type: EventOpen})
	h.last().paired = false
	h.close(401)
	if h.state() != "parked" || len(h.timers) != 0 || h.last().cleared != 0 {
		t.Fatalf("state %q, timers %d", h.state(), len(h.timers))
	}
}

// New: WhatsApp asks for a restart right after a pairing; that redials in 1 s.
func TestIngestorRestartAfterPairing(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	h.connect()
	h.close(515)
	if len(h.timers) != 1 || h.timers[0].ms != 1_000 {
		t.Fatalf("timers %v", h.timers)
	}
}

// New: a first connect that fails (no network yet after a reboot) goes
// through the backoff like any close, instead of leaving the ingestor in
// connecting for good.
func TestIngestorFailedFirstConnectRedials(t *testing.T) {
	h := newHarness(t, harnessOpts{dialErr: func(n int) error {
		if n == 0 {
			return errors.New("dial tcp: lookup web.whatsapp.com: no such host")
		}
		return nil
	}})
	if err := h.ing.Connect(bg); err == nil {
		t.Fatal("Connect hid the dial error")
	}
	if h.state() != "closed" {
		t.Fatalf("state %q", h.state())
	}
	if len(h.timers) != 1 || h.timers[0].ms != BaseMs {
		t.Fatalf("timers %v", h.timers)
	}
	r := h.health()
	if db.Str(r, "socket") != "closed" || !strings.Contains(db.Str(r, "detail"), "no such host; reconnecting in 5 s") {
		t.Errorf("health %v", r)
	}
	if h.sockets[0].closed == 0 {
		t.Error("the failed socket was not closed")
	}
	h.timers[0].fn()
	if len(h.sockets) != 2 || h.sockets[1].connected != 1 || len(h.timers) != 1 {
		t.Fatalf("sockets %d, timers %v", len(h.sockets), h.timers)
	}
}

// New: a redial that fails schedules exactly one more.
func TestIngestorFailedRedialSchedulesOneMore(t *testing.T) {
	h := newHarness(t, harnessOpts{dialErr: func(n int) error {
		if n == 1 {
			return errors.New("connection refused")
		}
		return nil
	}})
	h.connect()
	h.close(428)
	h.timers[0].fn()
	if len(h.timers) != 2 {
		t.Fatalf("timers %v", h.timers)
	}
	h.timers[1].fn()
	if len(h.sockets) != 3 || h.sockets[2].connected != 1 {
		t.Fatalf("sockets %d", len(h.sockets))
	}
}

// New: an archive event's raw row is written as it is emitted, before it
// waits in the queue, so a stop can't lose it; the worker then applies that
// row instead of writing a second one.
func TestIngestorWritesTheRawRowBeforeQueueing(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	h.connect()
	h.send(SocketEvent{Type: EventOpen})
	h.last().emit(archive(t, w.Text(w.DMPN(false), "m", w.At("2026-11-13T01:00:00Z"))))
	if n := h.count("SELECT count(*) AS n FROM raw_events WHERE processed_at IS NULL AND error IS NULL"); n != 1 {
		t.Fatalf("%d pending raw rows while queued", n)
	}
	if n := h.count("SELECT count(*) AS n FROM messages"); n != 0 {
		t.Fatalf("%d messages before the worker ran", n)
	}
	h.settle()
	if n := h.count("SELECT count(*) AS n FROM raw_events"); n != 1 {
		t.Errorf("%d raw rows after apply", n)
	}
	if n := h.count("SELECT count(*) AS n FROM raw_events WHERE processed_at IS NOT NULL"); n != 1 {
		t.Errorf("raw row not marked processed")
	}
	if n := h.count("SELECT count(*) AS n FROM messages"); n != 1 {
		t.Errorf("%d messages", n)
	}
	// A closed socket's late events (whatsmeow finishing a history download
	// after the disconnect) are still recorded and applied.
	old := h.last()
	h.close(428)
	h.sendFrom(old, archive(t, w.Text(w.DMPN(false), "late", w.At("2026-11-13T01:01:00Z"))))
	if n := h.count("SELECT count(*) AS n FROM raw_events WHERE processed_at IS NOT NULL"); n != 2 {
		t.Errorf("%d applied raw rows after a late event", n)
	}
	if n := h.count("SELECT count(*) AS n FROM messages"); n != 2 {
		t.Errorf("%d messages after a late event", n)
	}
}

// hungStatus blocks every "closed" write until release is closed.
type hungStatus struct {
	IngestStore
	entered chan struct{}
	release chan struct{}
}

func (h hungStatus) SetSocket(ctx context.Context, socket string, detail *string, now int64) error {
	if socket == "closed" {
		h.entered <- struct{}{}
		<-h.release
	}
	return h.IngestStore.SetSocket(ctx, socket, detail, now)
}

// New: the status write after a close runs once the ingestor's mutex is
// released, so a hung database never holds up the redial.
func TestIngestorRedialDoesNotWaitOnAHungStatusWrite(t *testing.T) {
	hs := hungStatus{entered: make(chan struct{}, 1), release: make(chan struct{})}
	h := newHarness(t, harnessOpts{store: func(s IngestStore) IngestStore { hs.IngestStore = s; return hs }})
	h.connect()
	h.last().emit(SocketEvent{Type: EventClosed, Code: 428})
	ev := <-h.ing.life
	handled := make(chan struct{})
	go func() { h.ing.handle(bg, ev); close(handled) }()
	<-hs.entered
	if len(h.timers) != 1 {
		t.Fatalf("timers %v", h.timers)
	}
	redialed := make(chan struct{})
	go func() { h.timers[0].fn(); close(redialed) }()
	select {
	case <-redialed:
	case <-time.After(5 * time.Second):
		close(hs.release)
		t.Fatal("the redial waited on the hung status write")
	}
	close(hs.release)
	<-handled
	if len(h.sockets) != 2 {
		t.Errorf("sockets %d", len(h.sockets))
	}
}

// blockedApply holds every archive apply until release is closed.
type blockedApply struct {
	IngestStore
	entered chan struct{}
	release chan struct{}
}

func (b blockedApply) ApplyRecorded(ctx context.Context, rawID int64, kind string, payload []byte, now int64) (store.Result, error) {
	b.entered <- struct{}{}
	<-b.release
	return b.IngestStore.ApplyRecorded(ctx, rawID, kind, payload, now)
}

// New: a close that arrives while a history blob is still applying is
// redialed at once, not after the archive queue drains (Node set the redial
// timer in onConnection, before any database write). Events queued from the
// closed socket still land.
func TestIngestorRedialsWhileAnArchiveApplyIsBlocked(t *testing.T) {
	ba := blockedApply{entered: make(chan struct{}, 4), release: make(chan struct{})}
	h := newHarness(t, harnessOpts{store: func(s IngestStore) IngestStore { ba.IngestStore = s; return ba }})
	timerSet := make(chan struct{}, 4)
	after := h.ing.d.AfterFunc
	h.ing.d.AfterFunc = func(ms int64, fn func()) { after(ms, fn); timerSet <- struct{}{} }
	h.connect()
	h.send(SocketEvent{Type: EventOpen})
	done := make(chan struct{})
	go func() { h.ing.Run(bg); close(done) }()
	s := h.last()
	s.emit(archive(t, w.Text(w.DMPN(false), "blob", w.At("2026-11-13T01:00:00Z"))))
	s.emit(archive(t, w.Text(w.DMPN(false), "after", w.At("2026-11-13T01:00:01Z"))))
	<-ba.entered
	s.emit(SocketEvent{Type: EventClosed, Code: 428})
	select {
	case <-timerSet:
	case <-time.After(5 * time.Second):
		close(ba.release)
		t.Fatal("the close waited for the archive apply")
	}
	if st := h.state(); st != "closed" {
		t.Errorf("state %q", st)
	}
	close(ba.release)
	h.ing.Stop()
	<-done
	if n := h.count("SELECT count(*) AS n FROM messages"); n != 2 {
		t.Errorf("%d messages after the close", n)
	}
}

type failingStatus struct{ IngestStore }

func (failingStatus) SetSocket(context.Context, string, *string, int64) error {
	return errors.New("database unreachable")
}

// New: a socket state the database can't record is logged, and the redial
// still happens.
func TestIngestorStatusWriteFailureNeverStopsTheLifecycle(t *testing.T) {
	h := newHarness(t, harnessOpts{store: func(s IngestStore) IngestStore { return failingStatus{s} }})
	h.connect()
	h.send(SocketEvent{Type: EventOpen})
	if h.state() != "open" {
		t.Fatalf("state %q", h.state())
	}
	h.close(428)
	if len(h.timers) != 1 {
		t.Fatalf("timers %v", h.timers)
	}
	if !strings.Contains(strings.Join(h.logs, "\n"), "could not record socket state: database unreachable") {
		t.Errorf("logs %v", h.logs)
	}
}

// New: Stop still applies the archive events already queued, then Run returns.
func TestIngestorStopDrainsTheQueue(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	h.connect()
	h.send(SocketEvent{Type: EventOpen})
	s := h.last()
	for i := range 5 {
		s.emit(archive(t, w.Text(w.DMPN(false), "m", w.At("2026-11-13T01:00:00Z")+int64(i))))
	}
	h.ing.Stop()
	done := make(chan struct{})
	go func() { h.ing.Run(bg); close(done) }()
	<-done
	if n := h.count("SELECT count(*) AS n FROM messages"); n != 5 {
		t.Errorf("%d messages after stop", n)
	}
	// emit after Stop never blocks.
	for range QueueSize + 10 {
		s.emit(SocketEvent{Type: EventOpen})
	}
}

/* ------------------------------------------------------ backoff (ingestor.test.ts) */

// Node: "grows from 5 s to a 10 min cap"
func TestBackoffGrowsToTheCap(t *testing.T) {
	b := NewBackoff(func() float64 { return 0.999 })
	var waits []int64
	for i := range 12 {
		waits = append(waits, b.Next(int64(i)*10*Hour))
	}
	if waits[0] != BaseMs {
		t.Errorf("first wait %d", waits[0])
	}
	for _, x := range waits {
		if x > CapMs {
			t.Errorf("wait %d over the cap", x)
		}
	}
	if waits[11] < CapMs-1000 {
		t.Errorf("last wait %d", waits[11])
	}
}

// Node: "never dials more than MAX_PER_HOUR times in a rolling hour"
func TestBackoffMaxPerHour(t *testing.T) {
	b := NewBackoff(func() float64 { return 0 })
	var now int64
	var dials []int64
	for range 20 {
		now += b.Next(now)
		dials = append(dials, now)
	}
	for _, d := range dials {
		n := 0
		for _, x := range dials {
			if x >= d && x < d+Hour {
				n++
			}
		}
		if n > MaxPerHour {
			t.Fatalf("%d dials in an hour", n)
		}
	}
}

// Node: "a stable connection resets the backoff"
func TestBackoffStableConnectionResets(t *testing.T) {
	b := NewBackoff(func() float64 { return 0.999 })
	for i := range 6 {
		b.Next(int64(i) * Hour)
	}
	b.Opened(0, 11*Minute)
	if x := b.Next(100 * Hour); x >= BaseMs*2 {
		t.Errorf("wait %d after a stable connection", x)
	}
}
