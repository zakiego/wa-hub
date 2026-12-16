package store

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"google.golang.org/protobuf/proto"

	"github.com/zakiego/wa-hub/internal/db"
	"github.com/zakiego/wa-hub/internal/event"
	w "github.com/zakiego/wa-hub/internal/watest"
)

// NOW is when the tests' events arrive.
var NOW = time.Date(2026, 11, 13, 5, 0, 0, 0, time.UTC).UnixMilli()

var bg = context.Background()

// strictDB fails the test when the store calls the DB itself while one of its
// own transactions is open, which would deadlock on a real DB (see the db
// package comment). It also counts transactions.
type strictDB struct {
	db.DB
	t    testing.TB
	inTx atomic.Bool
	txs  atomic.Int64
}

func (d *strictDB) check() {
	if d.inTx.Load() {
		d.t.Errorf("the store called the DB from inside its own Tx")
		panic("deadlock: DB called inside its own Tx")
	}
}

func (d *strictDB) Get(ctx context.Context, q string, args ...any) (db.Row, error) {
	d.check()
	return d.DB.Get(ctx, q, args...)
}

func (d *strictDB) All(ctx context.Context, q string, args ...any) ([]db.Row, error) {
	d.check()
	return d.DB.All(ctx, q, args...)
}

func (d *strictDB) Run(ctx context.Context, q string, args ...any) (db.Result, error) {
	d.check()
	return d.DB.Run(ctx, q, args...)
}

func (d *strictDB) Tx(ctx context.Context, fn func(q db.Sql) error) error {
	d.check()
	d.txs.Add(1)
	d.inTx.Store(true)
	defer d.inTx.Store(false)
	return d.DB.Tx(ctx, fn)
}

type fixture struct {
	t     *testing.T
	raw   db.DB // for the test's own reads and writes
	db    *strictDB
	store *Store
}

func fresh(t *testing.T) *fixture { return freshWith(t, "vorneo", true, "all") }

func freshWith(t *testing.T, account string, groups bool, media string) *fixture {
	t.Helper()
	raw := w.FreshDB(t, account)
	sd := &strictDB{DB: raw, t: t}
	return &fixture{t: t, raw: raw, db: sd, store: New(sd, groups, media)}
}

func (f *fixture) ingest(kind string, payload []byte) Result {
	f.t.Helper()
	r, err := f.store.Ingest(bg, kind, payload, NOW)
	if err != nil {
		f.t.Fatalf("ingest %s: %v", kind, err)
	}
	return r
}

func (f *fixture) live(msgs ...w.Msg) {
	f.t.Helper()
	for _, m := range msgs {
		f.ingest(event.KindMessage, m.Payload(f.t))
	}
}

func (f *fixture) history(h *waHistorySync.HistorySync) Result {
	f.t.Helper()
	var total Result
	for _, p := range w.HistoryPayloads(f.t, h) {
		total.add(f.ingest(event.KindHistory, p))
	}
	return total
}

func (f *fixture) json(kind string, v any) Result {
	f.t.Helper()
	b, err := event.Encode(v)
	if err != nil {
		f.t.Fatal(err)
	}
	return f.ingest(kind, b)
}

func (f *fixture) all(q string, args ...any) []db.Row {
	f.t.Helper()
	rows, err := f.raw.All(bg, q, args...)
	if err != nil {
		f.t.Fatal(err)
	}
	return rows
}

func (f *fixture) get(q string, args ...any) db.Row {
	f.t.Helper()
	r, err := f.raw.Get(bg, q, args...)
	if err != nil {
		f.t.Fatal(err)
	}
	return r
}

func (f *fixture) run(q string, args ...any) {
	f.t.Helper()
	if _, err := f.raw.Run(bg, q, args...); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) n(q string, args ...any) int64 {
	f.t.Helper()
	return db.Int(f.get(q, args...), "n")
}

func (f *fixture) chats() []db.Row { return f.all("SELECT * FROM chats ORDER BY id") }

func (f *fixture) onlyChat() db.Row {
	f.t.Helper()
	all := f.chats()
	if len(all) != 1 {
		f.t.Fatalf("expected one chat, got %d", len(all))
	}
	return all[0]
}

func eq[T comparable](t *testing.T, what string, got, want T) {
	t.Helper()
	if got != want {
		t.Errorf("%s: got %v, want %v", what, got, want)
	}
}

func intP(r db.Row, col string) any {
	if p := db.IntP(r, col); p != nil {
		return *p
	}
	return nil
}

func progress(n uint32) *uint32 { return proto.Uint32(n) }
