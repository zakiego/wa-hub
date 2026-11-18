package store

import (
	"testing"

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
