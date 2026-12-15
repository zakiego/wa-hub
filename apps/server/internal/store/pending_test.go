package store

import (
	"context"
	"testing"

	"github.com/zakiego/wa-hub/internal/db"
	"github.com/zakiego/wa-hub/internal/event"
	w "github.com/zakiego/wa-hub/internal/watest"
)

// New: an event recorded raw but never applied (a stop cut the ingest's
// queue short) is applied on the next start, once, in id order. Rows that
// failed, rows already applied and rows newer than the bound are left alone.
func TestApplyPendingAppliesWhatAStopCutOff(t *testing.T) {
	f := fresh(t)
	t1 := w.At("2026-11-13T01:00:00Z")
	f.live(w.Text(w.DMPN(false), "applied before the stop", t1))
	var ids []int64
	for i, body := range []string{"queued 1", "queued 2", "failed"} {
		id, err := f.store.Record(bg, event.KindMessage, w.Text(w.DMPN(false), body, t1+int64(i+1)*60).Payload(t), NOW+int64(i))
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	f.run("UPDATE raw_events SET error = 'bad payload' WHERE id = ?", ids[2])
	upTo, err := f.store.LastRawID(bg)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, "upTo", upTo, ids[2])
	// Recorded after start-up: the live worker applies this one, not ApplyPending.
	if _, err := f.store.Record(bg, event.KindMessage, w.Text(w.DMPN(false), "live", t1+600).Payload(t), NOW); err != nil {
		t.Fatal(err)
	}
	eq(t, "messages before", f.n("SELECT count(*) AS n FROM messages"), 1)

	seen := 0
	applied, failed, err := f.store.ApplyPending(bg, upTo, func(Result) { seen++ })
	if err != nil {
		t.Fatal(err)
	}
	eq(t, "applied", applied, 2)
	eq(t, "failed", failed, 0)
	eq(t, "seen", seen, 2)
	eq(t, "messages after", f.n("SELECT count(*) AS n FROM messages"), 3)
	eq(t, "raw rows", f.n("SELECT count(*) AS n FROM raw_events"), 5)
	eq(t, "still pending", f.n("SELECT count(*) AS n FROM raw_events WHERE processed_at IS NULL AND error IS NULL"), 1)
	eq(t, "received_at kept as processed_at", f.n("SELECT processed_at AS n FROM raw_events WHERE id = ?", ids[1]), NOW+1)

	again, _, err := f.store.ApplyPending(bg, upTo, nil)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, "applied again", again, 0)
}

// cancelOnTx cancels the context the first time the store opens a
// transaction, the way a stop lands while ApplyPending is inside a blob.
type cancelOnTx struct {
	db.DB
	cancel context.CancelFunc
	done   bool
}

func (d *cancelOnTx) Tx(ctx context.Context, fn func(q db.Sql) error) error {
	if !d.done {
		d.done = true
		d.cancel()
		return ctx.Err()
	}
	return d.DB.Tx(ctx, fn)
}

// New: a stop while start-up recovery is applying a row leaves the row as it
// was, not failed, so the next start applies it.
func TestApplyPendingLeavesARowAStopCutShort(t *testing.T) {
	raw := w.FreshDB(t, "vorneo")
	ctx, cancel := context.WithCancel(bg)
	defer cancel()
	cdb := &cancelOnTx{DB: raw, cancel: cancel}
	s := New(cdb, true, "all")
	t1 := w.At("2026-11-13T01:00:00Z")
	if _, err := s.Record(bg, event.KindMessage, w.Text(w.DMPN(false), "queued", t1).Payload(t), NOW); err != nil {
		t.Fatal(err)
	}
	upTo, err := s.LastRawID(bg)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.ApplyPending(ctx, upTo, nil); err == nil {
		t.Fatal("ApplyPending: want the cancel back")
	}
	count := func(q string) int64 {
		t.Helper()
		row, err := raw.Get(bg, q)
		if err != nil {
			t.Fatal(err)
		}
		return db.Int(row, "n")
	}
	eq(t, "errors after the stop", count("SELECT count(*) AS n FROM raw_events WHERE error IS NOT NULL"), 0)

	applied, failed, err := s.ApplyPending(bg, upTo, nil)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, "applied", applied, 1)
	eq(t, "failed", failed, 0)
	eq(t, "messages", count("SELECT count(*) AS n FROM messages"), 1)
}

// New: a row the Node ingest (Baileys) left unapplied is not the Go store's
// to apply. ApplyPending leaves it as it is (ADR 0007) and doesn't count it.
func TestApplyPendingLeavesBaileysRowsAlone(t *testing.T) {
	f := fresh(t)
	f.run("INSERT INTO raw_events (kind, received_at, payload) VALUES ('messages.upsert', ?, '{}')", NOW)
	if _, err := f.store.Record(bg, event.KindMessage, w.Text(w.DMPN(false), "queued", w.At("2026-11-13T01:00:00Z")).Payload(t), NOW); err != nil {
		t.Fatal(err)
	}
	upTo, err := f.store.LastRawID(bg)
	if err != nil {
		t.Fatal(err)
	}
	applied, failed, err := f.store.ApplyPending(bg, upTo, nil)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, "applied", applied, 1)
	eq(t, "failed", failed, 0)
	eq(t, "baileys row untouched", f.n("SELECT count(*) AS n FROM raw_events WHERE kind = 'messages.upsert' AND processed_at IS NULL AND error IS NULL"), 1)
}
