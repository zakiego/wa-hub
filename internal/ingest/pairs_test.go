package ingest

import (
	"errors"
	"strings"
	"testing"

	"github.com/zakiego/wa-hub/internal/db"
	"github.com/zakiego/wa-hub/internal/pairing"
)

// Relinking from the dashboard: the ingest polls the account's pair_requests
// row while parked, pairs with the request's number and writes the code and
// the outcome back (internal/pairing).

const dashPhone = "6285123456789"

func noNumber() *string { s := ""; return &s }

// parkedUnpaired is an ingestor with no device and no WA_PAIR_NUMBER: it
// parks as not paired at once.
func parkedUnpaired(t *testing.T) *harness {
	t.Helper()
	h := newHarness(t, harnessOpts{unpaired: true, pairNumber: noNumber(), pairs: true})
	h.connect()
	if h.state() != "parked" {
		t.Fatalf("state %q", h.state())
	}
	return h
}

func (h *harness) request(phone string) *pairing.Request {
	h.t.Helper()
	r, err := pairing.Create(bg, h.db, "vorneo", phone, "zaki@example.com", h.clock)
	if err != nil {
		h.t.Fatal(err)
	}
	return r
}

func (h *harness) pairRow() *pairing.Request {
	h.t.Helper()
	r, err := pairing.Get(bg, h.db, "vorneo")
	if err != nil {
		h.t.Fatal(err)
	}
	return r
}

func (h *harness) poll() {
	h.t.Helper()
	h.ing.PollPairs(bg)
	h.settle()
}

func TestPairsFromTheDashboard(t *testing.T) {
	h := parkedUnpaired(t)
	h.poll()
	if len(h.sockets) != 1 || h.sockets[0].connected != 0 {
		t.Fatal("dialed with no request")
	}
	req := h.request(dashPhone)
	h.poll()
	if len(h.sockets) != 2 || h.last().connected != 1 {
		t.Fatalf("sockets %d, connected %d", len(h.sockets), h.last().connected)
	}
	if hl := h.health(); db.Str(hl, "socket") != "connecting" || !strings.Contains(db.Str(hl, "detail"), "dashboard") {
		t.Errorf("health %v", hl)
	}
	if r := h.pairRow(); r.Status != pairing.StatusTaken {
		t.Fatalf("row %+v", r)
	}
	h.send(SocketEvent{Type: EventPairingReady})
	if got := h.last().codes; len(got) != 1 || got[0] != dashPhone {
		t.Fatalf("codes %v", got)
	}
	r := h.pairRow()
	if r.ID != req.ID || r.Status != pairing.StatusCode || r.Code == nil || *r.Code != "ABCD-EFGH" || *r.CodeExpiresAt != h.clock+pairing.CodeTTLMs {
		t.Fatalf("row after the code %+v", r)
	}
	// Polling while pairing and in time changes nothing.
	h.poll()
	if len(h.sockets) != 2 {
		t.Fatal("redialed while the request is in time")
	}
	h.last().paired = true
	h.send(SocketEvent{Type: EventOpen})
	if h.state() != "open" {
		t.Fatalf("state %q", h.state())
	}
	r = h.pairRow()
	if r.Status != pairing.StatusPaired || r.Phone != nil || r.Code != nil {
		t.Fatalf("row after open %+v", r)
	}
	if db.Str(h.health(), "socket") != "open" {
		t.Error("health not open")
	}
	// Open: a new request is left alone.
	h.request(dashPhone)
	h.poll()
	if len(h.sockets) != 2 || h.pairRow().Status != pairing.StatusRequested {
		t.Error("took a request while open")
	}
}

func TestPairsRetryThenFailAndCanBeAskedAgain(t *testing.T) {
	h := parkedUnpaired(t)
	h.request(dashPhone)
	h.poll()
	for n := 1; n <= MaxPairingAttempts; n++ {
		h.send(SocketEvent{Type: EventPairingReady})
		h.close(0) // the codes ran out
		r := h.pairRow()
		if r.Status != pairing.StatusTaken || r.Code != nil || !strings.Contains(*r.Detail, "attempt") {
			t.Fatalf("attempt %d: row %+v", n, r)
		}
		h.timers[len(h.timers)-1].fn()
	}
	h.send(SocketEvent{Type: EventPairingReady})
	h.close(0)
	if h.state() != "parked" {
		t.Fatalf("state %q", h.state())
	}
	r := h.pairRow()
	if r.Status != pairing.StatusFailed || r.Phone != nil || !strings.HasPrefix(*r.Detail, pairing.ReasonPairingFailed) {
		t.Fatalf("row %+v", r)
	}
	detail := db.Str(h.health(), "detail")
	if !pairing.Relinkable("parked", &detail) {
		t.Fatalf("park after failed pairings is not relinkable: %q", detail)
	}
	n := len(h.sockets)
	h.request(dashPhone)
	h.poll()
	if len(h.sockets) != n+1 || h.pairRow().Status != pairing.StatusTaken {
		t.Fatal("a new request after the park was not taken")
	}
}

func TestPairsNewerRequestStartsOverAndDropsTheOldRedial(t *testing.T) {
	h := parkedUnpaired(t)
	h.request(dashPhone)
	h.poll()
	h.send(SocketEvent{Type: EventPairingReady})
	h.close(0) // waits out the backoff with a redial timer set
	stale := h.timers[len(h.timers)-1]
	n := len(h.sockets)
	b := h.request("6285100000000") // "Minta kode baru" with another number
	h.poll()
	if len(h.sockets) != n+1 {
		t.Fatalf("sockets %d, want %d", len(h.sockets), n+1)
	}
	stale.fn()
	if len(h.sockets) != n+1 {
		t.Fatal("the replaced request's redial dialed a second socket")
	}
	h.send(SocketEvent{Type: EventPairingReady})
	if got := h.last().codes; len(got) != 1 || got[0] != "6285100000000" {
		t.Fatalf("codes %v", got)
	}
	if r := h.pairRow(); r.ID != b.ID || r.Status != pairing.StatusCode {
		t.Fatalf("row %+v", r)
	}
	// Replacing while a code is showing closes that socket.
	old := h.last()
	h.request(dashPhone)
	h.poll()
	if old.closed != 1 || len(h.sockets) != n+2 {
		t.Fatalf("old socket closed %d, sockets %d", old.closed, len(h.sockets))
	}
}

func TestPairsCancelAndExpiryPark(t *testing.T) {
	h := parkedUnpaired(t)
	req := h.request(dashPhone)
	h.poll()
	h.send(SocketEvent{Type: EventPairingReady})
	sock := h.last()
	if ok, err := pairing.Cancel(bg, h.db, "vorneo", req.ID, h.clock); !ok || err != nil {
		t.Fatal(ok, err)
	}
	h.poll()
	if s, why := h.ing.State(); s != "parked" || why != pairing.ReasonCancelled {
		t.Fatalf("state %q %q", s, why)
	}
	if sock.closed != 1 {
		t.Error("the pairing socket stayed open")
	}
	if r := h.pairRow(); r.Status != pairing.StatusCancelled {
		t.Fatalf("row %+v", r)
	}

	h.request(dashPhone)
	h.poll()
	h.send(SocketEvent{Type: EventPairingReady})
	h.clock += pairing.RequestTTLMs
	h.poll()
	if s, why := h.ing.State(); s != "parked" || why != pairing.ReasonExpired {
		t.Fatalf("state %q %q", s, why)
	}
	if r := h.pairRow(); r.Status != pairing.StatusExpired || r.Phone != nil || r.Code != nil {
		t.Fatalf("row %+v", r)
	}
}

func TestPairsOnlyForAParkAPairingFixes(t *testing.T) {
	h := newHarness(t, harnessOpts{pairs: true})
	h.connect()
	h.send(SocketEvent{Type: EventOpen})
	h.close(403)
	h.request(dashPhone)
	h.poll()
	if len(h.sockets) != 1 || h.pairRow().Status != pairing.StatusRequested {
		t.Fatal("took a request while parked as restricted")
	}
}

func TestPairsRefusedWhileTheDeviceStoreHoldsADevice(t *testing.T) {
	// Logged out, but the next socket still reads as paired: pairing on top
	// would make two of ours on one number.
	h := newHarness(t, harnessOpts{pairs: true, pairNumber: noNumber()})
	h.connect()
	h.send(SocketEvent{Type: EventOpen})
	h.close(401)
	h.request(dashPhone)
	h.poll()
	if h.last().connected != 0 {
		t.Fatal("dialed with a device in the store")
	}
	_, why := h.ing.State()
	if !strings.Contains(why, "device store still holds a device") || pairing.Relinkable("parked", &why) {
		t.Fatalf("park reason %q", why)
	}
	if r := h.pairRow(); r.Status != pairing.StatusFailed || r.Phone != nil {
		t.Fatalf("row %+v", r)
	}
}

func TestPairsCodeRequestFailureEndsTheRequest(t *testing.T) {
	h := parkedUnpaired(t)
	h.request("6285123")
	h.poll()
	h.last().pairErr = errors.New("status 400")
	h.send(SocketEvent{Type: EventPairingReady})
	_, why := h.ing.State()
	if h.state() != "parked" || !strings.Contains(why, "status 400") || !pairing.Relinkable("parked", &why) {
		t.Fatalf("state %q %q", h.state(), why)
	}
	if r := h.pairRow(); r.Status != pairing.StatusFailed || r.Phone != nil {
		t.Fatalf("row %+v", r)
	}
}

func TestPairsResumeARequestAStoppedIngestHadTaken(t *testing.T) {
	h := parkedUnpaired(t)
	req := h.request(dashPhone)
	if _, err := pairing.Take(bg, h.db, "vorneo", h.clock); err != nil {
		t.Fatal(err)
	}
	h.poll()
	if r := h.pairRow(); len(h.sockets) != 2 || r.ID != req.ID || r.Status != pairing.StatusTaken {
		t.Fatalf("sockets %d, row %+v", len(h.sockets), r)
	}
}

func TestPairsWithoutAQueueKeepTheEnvPath(t *testing.T) {
	h := newHarness(t, harnessOpts{unpaired: true, pairNumber: noNumber()})
	h.connect()
	h.request(dashPhone)
	h.poll()
	if len(h.sockets) != 1 {
		t.Fatal("polled without a pair queue")
	}
}

// whatsmeow saves the device when the phone links, then asks for a restart
// (515) before any open; the redial must be an ordinary one, not a refusal.
func TestPairsCompleteOnTheRestartAfterLinking(t *testing.T) {
	h := parkedUnpaired(t)
	h.request(dashPhone)
	h.poll()
	h.send(SocketEvent{Type: EventPairingReady})
	h.last().paired = true
	h.close(515)
	if r := h.pairRow(); r.Status != pairing.StatusPaired || r.Phone != nil {
		t.Fatalf("row after 515 %+v", r)
	}
	if len(h.timers) == 0 || h.timers[len(h.timers)-1].ms != 1_000 {
		t.Fatalf("timers %v", h.timers)
	}
	h.ing.mu.Lock()
	h.ing.d.NewSocket = func(emit func(SocketEvent)) (Socket, error) {
		s := &fakeSocket{emit: emit, paired: true}
		h.sockets = append(h.sockets, s)
		return s, nil
	}
	h.ing.mu.Unlock()
	h.timers[len(h.timers)-1].fn()
	if h.state() != "connecting" || h.last().connected != 1 {
		t.Fatalf("state %q after the redial", h.state())
	}
	h.send(SocketEvent{Type: EventOpen})
	if h.state() != "open" {
		t.Fatalf("state %q", h.state())
	}
	if strings.Contains(strings.Join(h.logs, "\n"), dashPhone) {
		t.Error("the full number reached the log")
	}
}

func TestPairsSweptWhileNotPairing(t *testing.T) {
	h := newHarness(t, harnessOpts{pairs: true})
	h.connect()
	h.send(SocketEvent{Type: EventOpen})
	h.request(dashPhone)
	h.clock += pairing.RequestTTLMs
	h.poll()
	if r := h.pairRow(); r.Status != pairing.StatusExpired || r.Phone != nil {
		t.Fatalf("row %+v", r)
	}
}
