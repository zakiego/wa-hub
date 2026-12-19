// Command wa-hub-ingest is the ingest container. With no ACCOUNT_ID it is the
// supervisor (supervisor.go, ADR 0012): one child process per account in
// hub.db. With ACCOUNT_ID it is one such child: one whatsmeow socket on one
// account's number (ADR 0003), writing into that account's archive (a
// Lumbung database and bucket, ADR 0002, or files under DATA_DIR/<id>/). It
// reads everything and sends only the texts the app queued for it, on
// accounts whose policy allows sending (ADR 0009).
//
// Env:
//
//	ACCOUNT_ID          the account this process holds, from hub.db. Unset runs
//	                    the supervisor, which sets it for each child
//	LUMBUNG_URL         the engine's base URL, for the accounts kept in Lumbung.
//	                    Unset: every archive is a local file (DATA_DIR/<account>/inbox.db)
//	                    with local media, as in dev
//	LUMBUNG_TOKEN_<ID>  else the Docker secret /run/secrets/lumbung-token-<id>
//	DATA_DIR            default /data. Holds hub.db, the app's database, and each
//	                    account's pairing at DATA_DIR/<id>/whatsmeow.db
//	WA_PAIR_NUMBER      digits, only needed to pair from the shell. The dashboard's
//	                    Status page pairs a parked account without it (internal/pairing).
//	WA_PAIR_POLL        "off" stops looking for pair requests from the dashboard
//	WA_BACKFILL         "off" stops asking the phone for older history
//	WA_AVATARS          "off" stops looking up profile photos
//	WA_REUPLOAD         "off" stops asking the phone to re-upload expired media
//	WA_SEND             "off" stops sending queued texts, whatever the policy says
//	LOG_LEVEL           whatsmeow's level, default warn
package main

import (
	"context"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"sync"
	"syscall"
	"time"

	_ "time/tzdata"

	"github.com/zakiego/wa-hub/internal/accounts"
	"github.com/zakiego/wa-hub/internal/db"
	"github.com/zakiego/wa-hub/internal/event"
	"github.com/zakiego/wa-hub/internal/hubdb"
	"github.com/zakiego/wa-hub/internal/ingest"
	"github.com/zakiego/wa-hub/internal/ingest/wasocket"
	"github.com/zakiego/wa-hub/internal/objects"
	"github.com/zakiego/wa-hub/internal/pairing"
	"github.com/zakiego/wa-hub/internal/store"
)

// HistoryQuietMs: this long after the last initial history chunk with the
// sync still running, it is marked done. WhatsApp doesn't always send
// progress 100.
const HistoryQuietMs int64 = 30 * 60_000

// DrainTimeout is how long a stop waits for queued events to land.
const DrainTimeout = 10 * time.Second

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	cwd, _ := os.Getwd()
	os.Exit(run(ctx, env{getenv: os.Getenv, cwd: cwd, out: os.Stdout}))
}

type env struct {
	getenv func(string) string
	cwd    string
	out    io.Writer
	// newSocket replaces the whatsmeow device store in tests.
	newSocket func(emit func(ingest.SocketEvent)) (ingest.Socket, error)
	// afterFunc replaces time.AfterFunc in tests.
	afterFunc func(ms int64, fn func())
	// heartbeatMs replaces ingest.HeartbeatMs in tests.
	heartbeatMs int64
}

func nowMs() int64 { return time.Now().UnixMilli() }

func sleepMs(ctx context.Context, ms int64) error {
	t := time.NewTimer(time.Duration(ms) * time.Millisecond)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

var nonDigits = regexp.MustCompile(`\D`)

func run(ctx context.Context, e env) int {
	getenv := e.getenv
	log.SetOutput(e.out)
	log.SetFlags(0)
	logf := log.Printf
	dataDir := getenv("DATA_DIR")
	if dataDir == "" {
		dataDir = "/data"
	}
	id := getenv("ACCOUNT_ID")
	if id == "" {
		return supervise(ctx, e, dataDir)
	}

	account, err := loadAccount(ctx, dataDir, id)
	if err != nil {
		logf("[ingest] %v", err)
		return 1
	}
	policy := account.Policy
	cfg := db.ConfigFor(getenv, account, "")
	cfg.Now, cfg.Sleep = nowMs, sleepMs
	d, err := db.Open(ctx, cfg, account.ID, account.Label)
	if err != nil {
		logf("[ingest] %s: %v", account.ID, err)
		return 1
	}
	defer d.Close()
	st := store.New(d, policy.Groups, policy.Media).SkipKinds(policy.Skip)
	objs := objects.For(getenv, account)
	logf("[ingest:%s] database: %s; media: %s; media policy: %s; groups: %t; skip: %v", account.ID, d.Label(), objs.Label(), policy.Media, policy.Groups, policy.Skip)

	newSocket := e.newSocket
	if newSocket == nil {
		// Children of the supervisor share one DATA_DIR, so each keeps its
		// pairing in its own folder, beside its archive when that is local.
		deviceDir := filepath.Join(dataDir, account.ID)
		if err := os.MkdirAll(deviceDir, 0o755); err != nil {
			logf("[ingest] %v", err)
			return 1
		}
		c, err := wasocket.Open(ctx, deviceDir, getenv("LOG_LEVEL"), nowMs)
		if err != nil {
			logf("[ingest] %v", err)
			return 1
		}
		defer c.Close()
		newSocket = c.NewSocket
	}
	afterFunc := e.afterFunc
	if afterFunc == nil {
		afterFunc = func(ms int64, fn func()) { time.AfterFunc(time.Duration(ms)*time.Millisecond, fn) }
	}

	// The account's one pace, shared by every background request loop.
	po := ingest.DefaultPace()
	po.Timezone, po.QuietFrom, po.QuietUntil = policy.Timezone, policy.QuietHours.From, policy.QuietHours.Until
	pacer := ingest.NewPacer(po)

	var ing *ingest.Ingestor
	reuploadOn := getenv("WA_REUPLOAD") != "off"
	media := ingest.NewMediaQueue(ingest.MediaOptions{
		DB: d, Objects: objs, Account: account.ID, Reupload: reuploadOn, Skip: policy.Skip, Now: nowMs,
		Download: func(ctx context.Context, src []byte) ([]byte, error) { return ing.Download(ctx, src) },
	})
	var backfill *ingest.Backfill
	if getenv("WA_BACKFILL") != "off" {
		backfill = ingest.NewBackfill(ingest.BackfillOptions{
			Store: st, Pacer: pacer, Now: nowMs,
			GapMinMs: ingest.BackfillGapMinMs, GapMaxMs: ingest.BackfillGapMaxMs,
			Request: func() ingest.HistoryRequest { return ing.HistoryRequest() },
		})
	}
	var avatars *ingest.Avatars
	if getenv("WA_AVATARS") != "off" {
		ao := ingest.AvatarOptions{
			Store: st, Objects: objs, Account: account.ID, Pacer: pacer, Now: nowMs,
			Request: func() ingest.PictureRequest { return ing.PictureRequest() },
		}
		if backfill != nil {
			// Photos share the backfill's pace and take the slots it leaves idle.
			ao.Backfill = backfill
		}
		avatars = ingest.NewAvatars(ao)
	}
	var reupload *ingest.Reupload
	if reuploadOn {
		reupload = ingest.NewReupload(ingest.ReuploadOptions{
			DB: d, Pacer: pacer, Now: nowMs, OnQueued: media.Wake,
			Request: func() ingest.ReuploadRequest { return ing.ReuploadRequest() },
		})
	}
	pairPoll := getenv("WA_PAIR_POLL") != "off"
	var sender *ingest.Outbox
	if policy.Send && getenv("WA_SEND") != "off" {
		sender = ingest.NewOutbox(ingest.OutboxOptions{
			DB: d, Account: account.ID, Now: nowMs,
			Request: func() ingest.SendRequest { return ing.SendRequest() },
		})
	}
	logf("[ingest] backfill: %s; avatars: %s; reupload: %s; dashboard pairing: %s; sending: %s", onOff(backfill != nil), onOff(avatars != nil), onOff(reupload != nil), onOff(pairPoll), onOff(sender != nil))

	quiet := &historyQuiet{db: d, complete: st.HistoryComplete, now: nowMs, afterFunc: afterFunc, log: logf}
	deps := ingest.Deps{
		Store:      st,
		Media:      media,
		PairNumber: nonDigits.ReplaceAllString(getenv("WA_PAIR_NUMBER"), ""),
		Now:        nowMs,
		AfterFunc:  afterFunc,
		NewSocket: func(emit func(ingest.SocketEvent)) (ingest.Socket, error) {
			return newSocket(quiet.watch(emit))
		},
	}
	if backfill != nil {
		deps.Backfill = backfill
	}
	if pairPoll {
		deps.Pairs = pairing.Queue{DB: d}
	}
	ing = ingest.NewIngestor(deps)

	loops, stopLoops := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	start := func(run func(context.Context)) {
		wg.Add(1)
		go func() { defer wg.Done(); run(loops) }()
	}
	start(media.Run)
	if backfill != nil {
		start(backfill.Run)
	}
	if avatars != nil {
		start(avatars.Run)
	}
	if reupload != nil {
		start(reupload.Run)
	}
	if sender != nil {
		start(sender.Run)
	}
	// Polls only while parked for a reason a pairing fixes, or while pairing.
	start(func(ctx context.Context) { ing.RunPairs(ctx, pairing.PollMs) })
	queueDone := make(chan struct{})
	go func() { ing.Run(context.Background()); close(queueDone) }()

	// Events recorded raw before the last stop but never applied (they were
	// still queued when it came) are applied now, beside the live ones. The
	// bound is taken before the socket dials, so rows the new socket records
	// are left to the worker.
	if upTo, err := st.LastRawID(ctx); err != nil {
		logf("[ingest] could not look for unapplied events: %v", err)
	} else {
		start(func(ctx context.Context) {
			applied, failed, err := st.ApplyPending(ctx, upTo, func(r store.Result) {
				if len(r.Media) > 0 {
					media.Wake()
				}
			})
			if applied > 0 || failed > 0 {
				logf("[ingest] applied %d events left from the last stop (%d failed)", applied, failed)
			}
			if err != nil && ctx.Err() == nil {
				logf("[ingest] applying events left from the last stop failed: %v", err)
			}
			if ctx.Err() == nil {
				quiet.afterStart(ctx)
			}
		})
	}

	// A failed dial is logged and redialed by the ingestor itself.
	_ = ing.Connect(ctx)
	// The first beat comes after one interval, never at start: a crash loop
	// must not look alive, and must not write on every start.
	beatMs := e.heartbeatMs
	if beatMs == 0 {
		beatMs = ingest.HeartbeatMs
	}
	beat := time.NewTicker(time.Duration(beatMs) * time.Millisecond)
	defer beat.Stop()

	for {
		select {
		case <-beat.C:
			ing.Heartbeat(ctx)
		case <-ctx.Done():
			logf("[ingest] stopping: closing")
			stopLoops()
			ing.Stop()
			// Let the queued events land, but not past the stop grace period.
			select {
			case <-queueDone:
			case <-time.After(DrainTimeout):
				logf("[ingest] queue not drained after %s", DrainTimeout)
			}
			wg.Wait()
			return 0
		}
	}
}

// hubPath is the app's database, which holds the accounts (ADR 0012).
func hubPath(dataDir string) string { return filepath.Join(dataDir, "hub.db") }

// loadAccount reads account id from hub.db once. A child that should run a
// changed account is started again by the supervisor.
func loadAccount(ctx context.Context, dataDir, id string) (accounts.Account, error) {
	hub, err := hubdb.Open(ctx, hubPath(dataDir), nowMs)
	if err != nil {
		return accounts.Account{}, err
	}
	defer hub.Close()
	reg, err := hub.Registry(ctx)
	if err != nil {
		return accounts.Account{}, err
	}
	return reg.Require(id)
}

func onOff(on bool) string {
	if on {
		return "on"
	}
	return "off"
}

// historyQuiet marks the history sync done 30 minutes after the last initial
// history chunk if it is still running. It is about the database's state,
// not a socket's, so it survives a reconnect and writes through the store
// itself. While history chunks are recorded but not yet applied, the sync
// isn't over: it looks again 30 minutes later.
type historyQuiet struct {
	db        db.DB
	complete  func(ctx context.Context, now int64) error // Store.HistoryComplete
	now       func() int64
	afterFunc func(ms int64, fn func())
	log       func(string, ...any)

	mu   sync.Mutex
	last uint64
}

func (q *historyQuiet) watch(emit func(ingest.SocketEvent)) func(ingest.SocketEvent) {
	return func(ev ingest.SocketEvent) {
		emit(ev)
		if ev.Type != ingest.EventArchive || ev.Kind != event.KindHistory || ev.OnDemand {
			return
		}
		q.arm()
	}
}

// afterStart arms the timer once if the sync is still running after the
// start-up recovery: chunks a stop left behind were applied, and none may
// ever arrive on the new socket to arm it.
func (q *historyQuiet) afterStart(ctx context.Context) {
	if q.running(ctx) {
		q.arm()
	}
}

func (q *historyQuiet) arm() {
	q.mu.Lock()
	q.last++
	n := q.last
	q.mu.Unlock()
	q.afterFunc(HistoryQuietMs, func() { q.fire(n) })
}

func (q *historyQuiet) fire(n uint64) {
	q.mu.Lock()
	latest := q.last == n
	q.mu.Unlock()
	if !latest {
		return
	}
	ctx := context.Background()
	// Chunks still waiting come first, whatever the state says: a chunk sets
	// running only in its last transaction, so the state can still read
	// pending (or done from an earlier sync) while one applies. A failed read
	// re-arms too, so no timer is lost to one bad answer.
	r, err := q.db.Get(ctx, "SELECT count(*) AS n FROM raw_events WHERE processed_at IS NULL AND error IS NULL AND kind = ?", event.KindHistory)
	if err != nil {
		q.log("[ingest] history status failed: %v", err)
		q.arm()
		return
	}
	if db.Int(r, "n") > 0 {
		q.arm()
		return
	}
	if !q.running(ctx) {
		return
	}
	q.log("[ingest] history quiet for 30 min; marking it done")
	if err := q.complete(ctx, q.now()); err != nil {
		q.log("[ingest] history status failed: %v", err)
	}
}

func (q *historyQuiet) running(ctx context.Context) bool {
	r, err := q.db.Get(ctx, "SELECT history_sync FROM accounts WHERE id = ?", q.db.Account())
	if err != nil {
		q.log("[ingest] history status failed: %v", err)
		return false
	}
	return db.Str(r, "history_sync") == "running"
}
