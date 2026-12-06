package ingest

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zakiego/wa-hub/internal/pairing"
	"github.com/zakiego/wa-hub/internal/store"
)

// Port of src/ingest/ingestor.ts: the socket's lifecycle, written against the
// Socket seam so tests drive it with a fake. The rules it enforces (README,
// socket rules):
//
//  1. Nothing here writes to people by itself: no receipt, no presence, no
//     message of its own. The one send is a text a person or a client with
//     the send scope queued (outbox.go, ADR 0009); internal/guard and
//     internal/ingest/wasocket's guard fail if any other write call shows
//     up. The other requests out are history and media re-upload from the
//     account's own phone and read-only profile photo lookups, on the
//     shared pace.
//  4. Calm reconnects (backoff.go).
//  5. Park on 401, 403, 405, 440 and 463: close, record why, and idle until a
//     person re-pairs. The process never exits, so no restart policy can loop it.
//     A park a new pairing fixes (logged out, not paired, pairing failed) waits
//     for a pair request from the dashboard (internal/pairing, PollPairs).
//  8. A heartbeat at most every 10 minutes, never on start.
//
// Socket events go through two queues, each with its own worker goroutine
// (Run). Archive events apply one at a time in the order they arrived, as
// Node's promise queue did. Lifecycle events (open, closed, pairing) have
// their own queue, so a close is redialed at once even while a history blob
// takes minutes to apply, as Node's onConnection was. An archive event's raw
// row is written before it is queued, so one that a stop leaves in the queue
// is still in raw_events, and the next start applies it (store.ApplyPending).

const (
	HeartbeatMs        int64 = 10 * 60_000
	MaxPairingAttempts       = 5
	// SweepMs is how often an ingest that isn't pairing ends a pair request
	// past its deadline, so its number never stays.
	SweepMs   int64 = 60_000
	QueueSize       = 8192
	// LifeQueueSize is the lifecycle queue's capacity: a few events per socket.
	LifeQueueSize = 256
)

const notPairedReason = pairing.ReasonNotPaired

// PairQueue is the dashboard's pair requests for this account.
// pairing.Queue implements it.
type PairQueue interface {
	// Take claims the active request, nil when there is none.
	Take(ctx context.Context, now int64) (*pairing.Request, error)
	// Current is the request as stored, ending it as expired past its deadline.
	Current(ctx context.Context, now int64) (*pairing.Request, error)
	SetCode(ctx context.Context, id, code string, now int64) error
	Waiting(ctx context.Context, id, detail string, now int64) error
	Finish(ctx context.Context, id, status, detail string, now int64) error
}

// IngestStore is what the ingestor writes. *store.Store implements it.
type IngestStore interface {
	Ingest(ctx context.Context, kind string, payload []byte, now int64) (store.Result, error)
	// Record stores an event raw as it arrives; ApplyRecorded applies it
	// once the worker reaches it.
	Record(ctx context.Context, kind string, payload []byte, now int64) (int64, error)
	ApplyRecorded(ctx context.Context, rawID int64, kind string, payload []byte, now int64) (store.Result, error)
	SetMe(ctx context.Context, pn, lid string) error
	SetSocket(ctx context.Context, socket string, detail *string, now int64) error
	Heartbeat(ctx context.Context, now int64) error
}

// Waker is a loop that can be told there is work.
type Waker interface{ Wake() }

// Answerer is the backfill: told when the socket opens and when an on-demand
// history page is stored.
type Answerer interface {
	Wake()
	Answered()
}

type Deps struct {
	Store    IngestStore
	Media    Waker    // may be nil
	Backfill Answerer // may be nil
	// NewSocket makes a socket that reports through emit. emit may be called
	// from any goroutine and never blocks once the ingestor has stopped.
	NewSocket  func(emit func(SocketEvent)) (Socket, error)
	PairNumber string
	// Pairs is the dashboard's pair requests; nil turns relinking from the
	// dashboard off and leaves PairNumber the only way to pair.
	Pairs PairQueue
	Log   func(string)
	Now   func() int64
	// AfterFunc runs fn after ms milliseconds. Nil means time.AfterFunc.
	AfterFunc func(ms int64, fn func())
	Backoff   *Backoff
	// QueueSize is the archive queue's capacity; 0 means QueueSize.
	QueueSize int
}

type Ingestor struct {
	d     Deps
	ctx   context.Context
	stop  context.CancelFunc
	queue chan SocketEvent // archive events
	life  chan SocketEvent // every other event

	mu     sync.Mutex
	socket Socket
	gen    uint64 // the current socket's generation; lifecycle events from others are dropped
	// liveGen mirrors gen for the emitter, which runs on whatsmeow's goroutine
	// and must not wait on mu.
	liveGen         atomic.Uint64
	state           string // idle, connecting, open, closed, parked, stopped
	parkedReason    string
	openedAt        int64
	pairingAttempts int
	askedForCode    bool
	// pair is the dashboard's pair request this ingestor is working on, nil
	// when none. Its number wins over PairNumber.
	pair *pairing.Request
	// swept is when PollPairs last swept while not pairing.
	swept atomic.Int64
	// later is database writes queued while mu was held, run by unlock.
	later []func()
}

func NewIngestor(d Deps) *Ingestor {
	if d.Log == nil {
		d.Log = func(m string) { log.Print(m) }
	}
	if d.Now == nil {
		panic("ingest: Deps.Now is required")
	}
	if d.AfterFunc == nil {
		d.AfterFunc = func(ms int64, fn func()) { time.AfterFunc(time.Duration(ms)*time.Millisecond, fn) }
	}
	if d.Backoff == nil {
		d.Backoff = NewBackoff(nil)
	}
	if d.QueueSize <= 0 {
		d.QueueSize = QueueSize
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Ingestor{d: d, ctx: ctx, stop: cancel, queue: make(chan SocketEvent, d.QueueSize), life: make(chan SocketEvent, LifeQueueSize), state: "idle"}
}

// State is the lifecycle state, and the park reason when parked.
func (i *Ingestor) State() (string, string) {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.state, i.parkedReason
}

func (i *Ingestor) logf(format string, a ...any) { i.d.Log(fmt.Sprintf(format, a...)) }

// emitter is the emit func handed to the socket of generation gen. It
// writes an archive event's raw row before queueing it, on whatsmeow's
// handler goroutine, so the event is kept before whatsmeow moves on.
// Archive events are kept whatever socket they came from: whatsmeow goes on
// downloading history and finishing handlers after a disconnect, and what
// it delivers then is still the account's messages.
func (i *Ingestor) emitter(gen uint64) func(SocketEvent) {
	return func(ev SocketEvent) {
		ev.gen = gen
		q := i.life
		if ev.Type == EventArchive {
			q = i.queue
			// Not cancelled by Stop: an event that arrives while stopping is
			// still worth keeping for the next start.
			id, err := i.d.Store.Record(context.WithoutCancel(i.ctx), ev.Kind, ev.Payload, i.d.Now())
			if err != nil {
				i.logf("[ingest] %s raw write failed: %s; storing it from the queue", ev.Kind, err)
			} else {
				ev.rawID = id
			}
		}
		select {
		case q <- ev:
		case <-i.ctx.Done():
		}
	}
}

// Connect makes a fresh socket and dials it. Without a device and without a
// pair number it parks at once, without dialing. A dial that fails (no
// network yet after a reboot) is recorded as closed and redialed through the
// backoff, like any close; the error is returned only for the caller to see.
func (i *Ingestor) Connect(ctx context.Context) error {
	i.mu.Lock()
	if i.state == "parked" || i.state == "stopped" {
		i.mu.Unlock()
		return nil
	}
	i.state = "connecting"
	i.askedForCode = false
	i.gen++
	i.liveGen.Store(i.gen)
	gen := i.gen
	i.mu.Unlock()

	sock, err := i.d.NewSocket(i.emitter(gen))
	if err != nil {
		i.connectFailed(gen, err)
		return err
	}
	i.mu.Lock()
	if gen != i.gen || i.state != "connecting" {
		i.mu.Unlock()
		sock.Close()
		return nil
	}
	i.socket = sock
	if !sock.Paired() && i.pairNumber() == "" {
		i.park(ctx, notPairedReason)
		i.mu.Unlock()
		return nil
	}
	if sock.Paired() && i.pair != nil {
		// Asked to pair while the device store holds a device: pairing on top
		// of it would leave two of ours on one number. A person looks first.
		i.park(ctx, "pair request refused: the device store still holds a device; see docs/deploy.md, runbook 6")
		i.mu.Unlock()
		return nil
	}
	i.mu.Unlock()
	if err := sock.Connect(ctx); err != nil {
		i.connectFailed(gen, err)
		return err
	}
	return nil
}

// connectFailed schedules the redial for a dial of generation gen that
// failed, unless something newer (a stop, a park, another socket) came first.
func (i *Ingestor) connectFailed(gen uint64, err error) {
	i.mu.Lock()
	defer i.unlock()
	if gen != i.gen || i.state != "connecting" {
		return
	}
	i.scheduleReconnect(i.ctx, i.d.Backoff.Next(i.d.Now()), fmt.Sprintf("connect failed: %s", err))
}

// Run hands queued events to the ingestor until Stop, then applies what is
// still queued and returns. Archive events apply one at a time on a goroutine
// of their own; lifecycle events are handled here, so neither waits on the other.
func (i *Ingestor) Run(ctx context.Context) {
	archived := make(chan struct{})
	go func() { defer close(archived); i.serve(ctx, i.queue) }()
	i.serve(ctx, i.life)
	<-archived
}

// serve handles the events of q one at a time until Stop, then what is
// still in q, and returns.
func (i *Ingestor) serve(ctx context.Context, q chan SocketEvent) {
	for {
		select {
		case ev := <-q:
			i.handle(ctx, ev)
		case <-i.ctx.Done():
			for {
				select {
				case ev := <-q:
					i.handle(ctx, ev)
				default:
					return
				}
			}
		case <-ctx.Done():
			return
		}
	}
}

func (i *Ingestor) handle(ctx context.Context, ev SocketEvent) {
	// An archive event is applied whatever socket it came from: its raw row
	// is already written, and dropping it would strand that row until the
	// next start.
	if ev.Type == EventArchive {
		i.archive(ctx, ev)
		return
	}
	i.mu.Lock()
	current := ev.gen == i.gen && i.socket != nil
	if !current {
		i.mu.Unlock()
		return
	}
	defer i.unlock()
	if i.state == "parked" || i.state == "stopped" {
		return
	}
	switch ev.Type {
	case EventPairingReady:
		i.pairingReady(ctx)
	case EventOpen:
		i.opened(ctx)
	case EventClosed:
		i.closed(ctx, ev)
	case EventPairFailed:
		i.pairingFailed(ctx, "pairing failed: "+ev.Reason)
	}
}

// archive stores one event. A failure leaves the raw row with its error, for
// replay after a fix.
func (i *Ingestor) archive(ctx context.Context, ev SocketEvent) {
	var res store.Result
	var err error
	if ev.rawID != 0 {
		res, err = i.d.Store.ApplyRecorded(ctx, ev.rawID, ev.Kind, ev.Payload, i.d.Now())
	} else {
		res, err = i.d.Store.Ingest(ctx, ev.Kind, ev.Payload, i.d.Now())
	}
	if err != nil {
		i.logf("[ingest] %s failed: %s", ev.Kind, err)
		return
	}
	if len(res.Media) > 0 && i.d.Media != nil {
		i.d.Media.Wake()
	}
	// An answer to a history request, now stored: the backfill checks what came.
	if ev.OnDemand && i.d.Backfill != nil {
		i.d.Backfill.Answered()
	}
}

func (i *Ingestor) pairingReady(ctx context.Context) {
	if i.socket.Paired() || i.askedForCode {
		return
	}
	number := i.pairNumber()
	if number == "" {
		i.park(ctx, notPairedReason)
		return
	}
	i.askedForCode = true
	code, err := i.socket.PairCode(ctx, number)
	if err != nil {
		i.logf("[ingest] pairing code request failed: %s", err)
		if i.pair != nil {
			// Most often WhatsApp refusing the number as typed: end the request
			// at once, so the dashboard can send another.
			i.park(ctx, fmt.Sprintf("%s: the code request failed (%s)", pairing.ReasonPairingFailed, err))
		}
		return
	}
	i.logf("[ingest] PAIRING CODE for %s: %s", pairing.Masked(number), code)
	i.d.Log("[ingest] On the phone: Linked devices > Link a device > Link with phone number instead")
	if p := i.pair; p != nil {
		now := i.d.Now()
		i.later = append(i.later, func() { i.recordPair(i.d.Pairs.SetCode(ctx, p.ID, code, now)) })
	}
}

// pairDone ends the dashboard's request as paired. Called with mu held.
func (i *Ingestor) pairDone(ctx context.Context, p *pairing.Request, now int64) {
	i.pair = nil
	i.logf("[ingest] paired from the dashboard (requested by %s)", p.Actor)
	i.later = append(i.later, func() { i.recordPair(i.d.Pairs.Finish(ctx, p.ID, pairing.StatusPaired, "", now)) })
}

// pairNumber is the number to pair with: the dashboard's request's, else
// WA_PAIR_NUMBER's. Called with mu held.
func (i *Ingestor) pairNumber() string {
	if i.pair != nil && i.pair.Phone != nil {
		return *i.pair.Phone
	}
	return i.d.PairNumber
}

func (i *Ingestor) opened(ctx context.Context) {
	now := i.d.Now()
	i.state = "open"
	i.openedAt = now
	i.pairingAttempts = 0
	pn, lid := i.socket.Me()
	if p := i.pair; p != nil {
		i.pairDone(ctx, p, now)
	}
	// Written once mu is released (unlock), so a store busy with a history
	// blob never holds up Stop or the socket's state.
	i.later = append(i.later, func() {
		i.record(i.d.Store.SetMe(ctx, pn, lid))
		i.record(i.d.Store.SetSocket(ctx, "open", nil, now))
	})
	shown := pn
	if shown == "" {
		shown = "?"
	}
	i.logf("[ingest] connected as %s", shown)
	if i.d.Backfill != nil {
		i.d.Backfill.Wake()
	}
}

func (i *Ingestor) closed(ctx context.Context, ev SocketEvent) {
	now := i.d.Now()
	i.d.Backoff.Opened(i.openedAt, now)
	i.openedAt = 0
	// Park codes come first: whatsmeow deletes its device store itself on a
	// logout, so a logged out socket already reads as unpaired here.
	if reason, ok := ParkCodes[ev.Code]; ok {
		i.park(ctx, reason)
		return
	}
	if p := i.pair; p != nil && i.socket.Paired() {
		// The phone linked: whatsmeow saved the device and asks for the restart
		// (515) before any open. The request is done; the redial is a normal one.
		i.pairDone(ctx, p, now)
	}
	if !i.socket.Paired() {
		// The pairing never completed (code expired or nobody typed it).
		i.pairingFailed(ctx, "")
		return
	}
	if ev.Code == 515 {
		// Restart required: WhatsApp's normal request right after a pairing.
		i.scheduleReconnect(ctx, 1_000, "restart required after pairing")
		return
	}
	why := "unknown"
	switch {
	case ev.Code != 0:
		why = fmt.Sprint(ev.Code)
	case ev.Reason != "":
		why = ev.Reason
	}
	i.scheduleReconnect(ctx, i.d.Backoff.Next(now), fmt.Sprintf("closed (%s)", why))
}

// pairingFailed counts a failed pairing and parks past MaxPairingAttempts.
// What's in the device store is a half-written attempt WhatsApp will reject
// again, so it is cleared before the redial.
func (i *Ingestor) pairingFailed(ctx context.Context, detail string) {
	i.pairingAttempts++
	if i.pairingAttempts > MaxPairingAttempts {
		i.park(ctx, fmt.Sprintf("%s %d times; ask for a new code on the dashboard's Status page, or check WA_PAIR_NUMBER and restart", pairing.ReasonPairingFailed, MaxPairingAttempts))
		return
	}
	if p := i.pair; p != nil {
		why := fmt.Sprintf("pairing did not complete (attempt %d of %d); asking for a new code", i.pairingAttempts, MaxPairingAttempts)
		if detail != "" {
			why = detail + "; asking for a new code"
		}
		now := i.d.Now()
		i.later = append(i.later, func() { i.recordPair(i.d.Pairs.Waiting(ctx, p.ID, why, now)) })
	}
	if detail != "" {
		i.logf("[ingest] %s", detail)
	}
	if err := i.socket.ClearDevice(ctx); err != nil {
		i.logf("[ingest] could not clear the half-finished pairing: %s", err)
	}
	i.scheduleReconnect(ctx, i.d.Backoff.Next(i.d.Now()), fmt.Sprintf("pairing did not complete (attempt %d)", i.pairingAttempts))
}

// record logs a socket state the database couldn't write, never returns it:
// the socket's own lifecycle must go on even while the database is unreachable.
func (i *Ingestor) record(err error) {
	if err != nil {
		i.logf("[ingest] could not record socket state: %s", err)
	}
}

// recordPair is record for the pair request row.
func (i *Ingestor) recordPair(err error) {
	if err != nil {
		i.logf("[ingest] could not record the pair request: %s", err)
	}
}

// detach closes the current socket and drops whatever it still reports.
// Called with mu held.
func (i *Ingestor) detach() {
	if i.socket != nil {
		i.socket.Close()
	}
	i.socket = nil
	i.gen++
	i.liveGen.Store(i.gen)
}

// unlock releases mu, then runs the database writes queued while it was held.
func (i *Ingestor) unlock() {
	later := i.later
	i.later = nil
	i.mu.Unlock()
	for _, fn := range later {
		fn()
	}
}

// scheduleReconnect is called with mu held, by a caller that releases it
// with unlock.
func (i *Ingestor) scheduleReconnect(ctx context.Context, ms int64, why string) {
	i.detach()
	i.state = "closed"
	// The timer is set first and the write waits until mu is released, so a
	// slow or hung database never delays a redial. It redials only if nothing
	// dialed or parked meanwhile (a new pair request starts its own socket).
	gen := i.gen
	i.d.AfterFunc(ms, func() { i.redial(gen) })
	secs := (ms + 500) / 1000
	detail := fmt.Sprintf("%s; reconnecting in %d s", why, secs)
	i.logf("[ingest] %s", detail)
	at := i.d.Now()
	i.later = append(i.later, func() { i.record(i.d.Store.SetSocket(ctx, "closed", &detail, at)) })
}

// redial dials again for the reconnect scheduled at generation gen.
// Connect itself schedules the next try when it fails.
func (i *Ingestor) redial(gen uint64) {
	if i.ctx.Err() != nil {
		return
	}
	i.mu.Lock()
	due := i.gen == gen && i.state == "closed"
	i.mu.Unlock()
	if !due {
		return
	}
	_ = i.Connect(i.ctx)
}

// Park stops talking to WhatsApp until a person acts. The process stays up and idle.
func (i *Ingestor) Park(ctx context.Context, reason string) {
	i.mu.Lock()
	defer i.unlock()
	i.park(ctx, reason)
}

func (i *Ingestor) park(ctx context.Context, reason string) {
	i.state = "parked"
	i.parkedReason = reason
	i.detach()
	i.logf("[ingest] PARKED: %s. See docs/deploy.md, runbook 6.", reason)
	now := i.d.Now()
	if p := i.pair; p != nil {
		// A park ends the dashboard's request with it, as failed.
		i.pair = nil
		i.recordPair(i.d.Pairs.Finish(ctx, p.ID, pairing.StatusFailed, reason, now))
	}
	i.record(i.d.Store.SetSocket(ctx, "parked", &reason, now))
}

/* ------------------------------------------------------------ pair requests */

// RunPairs calls PollPairs every ms until ctx or Stop. A no-op without Pairs.
func (i *Ingestor) RunPairs(ctx context.Context, ms int64) {
	if i.d.Pairs == nil {
		return
	}
	t := time.NewTicker(time.Duration(ms) * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-i.ctx.Done():
			return
		case <-t.C:
			i.PollPairs(ctx)
		}
	}
}

// PollPairs looks at the dashboard's pair request. Parked for a reason a
// pairing fixes, it takes a new request and dials with its number. While
// working on one, it starts over when a newer request replaces it ("Minta
// kode baru"), and parks again when it is cancelled or runs out of time.
// Otherwise (open, reconnecting, parked for anything else) it reads nothing.
func (i *Ingestor) PollPairs(ctx context.Context) {
	if i.d.Pairs == nil || i.ctx.Err() != nil {
		return
	}
	i.mu.Lock()
	active := i.pair
	waiting := i.state == "parked" && pairing.Relinkable("parked", &i.parkedReason)
	i.mu.Unlock()
	now := i.d.Now()
	switch {
	case active != nil:
		cur, err := i.d.Pairs.Current(ctx, now)
		if err != nil {
			i.logf("[ingest] could not read the pair request: %s", err)
			return
		}
		switch {
		case cur != nil && cur.ID == active.ID && cur.Active():
			// Still ours and in time.
		case cur != nil && cur.ID != active.ID && cur.Active():
			if req := i.take(ctx, now); req != nil {
				i.startPair(req, active.ID)
			}
		case cur != nil && cur.ID == active.ID && cur.Status == pairing.StatusExpired:
			i.stopPair(ctx, active.ID, pairing.ReasonExpired)
		default:
			// Cancelled, or replaced by a request that has ended already.
			i.stopPair(ctx, active.ID, pairing.ReasonCancelled)
		}
	case waiting:
		if req := i.take(ctx, now); req != nil {
			i.startPair(req, "")
		}
	case now-i.swept.Load() >= SweepMs:
		// Anything else (open, parked for another reason): a request nobody
		// took still has its number cleared once it runs out.
		i.swept.Store(now)
		if _, err := i.d.Pairs.Current(ctx, now); err != nil {
			i.logf("[ingest] could not read the pair request: %s", err)
		}
	}
}

func (i *Ingestor) take(ctx context.Context, now int64) *pairing.Request {
	req, err := i.d.Pairs.Take(ctx, now)
	if err != nil {
		i.logf("[ingest] could not take the pair request: %s", err)
		return nil
	}
	return req
}

// startPair leaves the park (or the request it replaces) and dials a fresh
// socket that pairs with req's number. replacing is the id of the request
// in progress it supersedes, "" when starting from a park.
func (i *Ingestor) startPair(req *pairing.Request, replacing string) {
	i.mu.Lock()
	switch {
	case i.state == "stopped" || i.ctx.Err() != nil:
		i.mu.Unlock()
		return
	case replacing == "" && (i.pair != nil || i.state != "parked" || !pairing.Relinkable("parked", &i.parkedReason)):
		i.mu.Unlock()
		return
	case replacing != "" && (i.pair == nil || i.pair.ID != replacing):
		i.mu.Unlock()
		return
	}
	if i.socket != nil && !i.socket.Paired() {
		// A pairing half done for the request this one replaces.
		if err := i.socket.ClearDevice(i.ctx); err != nil {
			i.logf("[ingest] could not clear the half-finished pairing: %s", err)
		}
	}
	i.detach()
	i.pair = req
	i.state = "idle"
	i.parkedReason = ""
	i.pairingAttempts = 0
	detail := "pairing requested from the dashboard; asking WhatsApp for a code"
	now := i.d.Now()
	ctx := i.ctx
	i.later = append(i.later, func() { i.record(i.d.Store.SetSocket(ctx, "connecting", &detail, now)) })
	i.unlock()
	i.logf("[ingest] pairing requested from the dashboard by %s", req.Actor)
	_ = i.Connect(i.ctx)
}

// stopPair drops request id (cancelled or expired, already written as such)
// and parks with reason, which leaves the account waiting for the next one.
func (i *Ingestor) stopPair(ctx context.Context, id, reason string) {
	i.mu.Lock()
	defer i.unlock()
	if i.pair == nil || i.pair.ID != id || i.state == "stopped" {
		return
	}
	i.pair = nil
	if i.socket != nil && !i.socket.Paired() {
		if err := i.socket.ClearDevice(ctx); err != nil {
			i.logf("[ingest] could not clear the half-finished pairing: %s", err)
		}
	}
	i.park(ctx, reason)
}

// Heartbeat is the throttled pulse: called every HeartbeatMs by the command,
// never at start.
func (i *Ingestor) Heartbeat(ctx context.Context) {
	if err := i.d.Store.Heartbeat(ctx, i.d.Now()); err != nil {
		i.logf("[ingest] heartbeat failed: %s", err)
	}
}

// Stop closes the socket and cancels pending redials. Run then applies what
// is still queued and returns. Archive events already queued still land.
func (i *Ingestor) Stop() {
	i.mu.Lock()
	if i.socket != nil {
		i.socket.Close()
	}
	if i.state != "parked" {
		i.state = "stopped"
	}
	i.mu.Unlock()
	i.stop()
}

// open is the current socket while the state is open, else nil.
func (i *Ingestor) open() Socket {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.state != "open" {
		return nil
	}
	return i.socket
}

// ErrOffline is what a request taken while open returns once the socket has
// gone away.
var ErrOffline = errors.New("socket is not open")

// HistoryRequest is the open socket's history request, for the backfill; nil
// while it's down.
func (i *Ingestor) HistoryRequest() HistoryRequest {
	s := i.open()
	if s == nil {
		return nil
	}
	return s.RequestHistory
}

// PictureRequest is the open socket's profile photo lookup, for the photo
// loop; nil while it's down.
func (i *Ingestor) PictureRequest() PictureRequest {
	s := i.open()
	if s == nil {
		return nil
	}
	return s.PictureURL
}

// ReuploadRequest is the open socket's media re-upload request, for the
// re-upload loop; nil while it's down.
func (i *Ingestor) ReuploadRequest() ReuploadRequest {
	s := i.open()
	if s == nil {
		return nil
	}
	return s.RequestReupload
}

// SendRequest is the open socket's text send, for the outbox loop; nil while
// it's down.
func (i *Ingestor) SendRequest() SendRequest {
	s := i.open()
	if s == nil {
		return nil
	}
	return s.SendText
}

// Download is the open socket's media download, for the media queue. It
// fails with ErrOffline while the socket is down.
func (i *Ingestor) Download(ctx context.Context, source []byte) ([]byte, error) {
	s := i.open()
	if s == nil {
		return nil, ErrOffline
	}
	return s.Download(ctx, source)
}
