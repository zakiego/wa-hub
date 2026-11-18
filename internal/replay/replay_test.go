package replay

import (
	"context"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/zakiego/wa-hub/internal/db"
	"github.com/zakiego/wa-hub/internal/event"
	"github.com/zakiego/wa-hub/internal/store"
	w "github.com/zakiego/wa-hub/internal/watest"
)

var (
	bg  = context.Background()
	NOW = time.Date(2026, 11, 13, 5, 0, 0, 0, time.UTC).UnixMilli()
)

func ingest(t *testing.T, s *store.Store, kind string, payload []byte) {
	t.Helper()
	if _, err := s.Ingest(bg, kind, payload, NOW); err != nil {
		t.Fatal(err)
	}
}

func rows(t *testing.T, d db.DB, q string) []db.Row {
	t.Helper()
	out, err := d.All(bg, q)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range out {
		delete(r, "raw_event_id")
	}
	return out
}

var tables = map[string]string{
	"chats":    "SELECT * FROM chats ORDER BY id",
	"messages": "SELECT * FROM messages ORDER BY id",
	"media":    "SELECT * FROM media ORDER BY id",
	"contacts": "SELECT * FROM contacts ORDER BY jid",
	"lid_map":  "SELECT * FROM lid_map ORDER BY lid",
}

// Node: "replaying raw_events into a fresh file rebuilds the same inbox"
func TestReplayRebuildsTheSameInbox(t *testing.T) {
	src := w.FreshDB(t, "vorneo")
	s := store.New(src, true, "all")
	ts := w.At("2026-11-13T01:00:00Z")
	m := w.Text(w.DMLID(false, false), "Via LID", ts)
	ingest(t, s, event.KindMessage, m.Payload(t))
	ingest(t, s, event.KindMessage, w.Edit(w.DMLID(false, false), m.Info.ID, "Via LID (diedit)", ts+5).Payload(t))
	b, _ := event.Encode(event.LIDMapping{LID: w.CustomerLIDJID, PN: w.CustomerPNJID})
	ingest(t, s, event.KindLIDMapping, b)
	ingest(t, s, event.KindMessage, w.Text(w.DMPN(true), "Siap", ts+60).Payload(t))
	ingest(t, s, event.KindMessage, w.Image(w.DMPN(false), "Foto", ts+70).Payload(t))
	b, _ = event.Encode(event.Contact{JID: w.CustomerPNJID, FullName: "Pak Uji"})
	ingest(t, s, event.KindContact, b)
	for _, p := range w.HistoryPayloads(t, w.History([]w.Msg{w.Text(w.Key{Chat: w.OtherPNJID}, "Lama", ts-600)}, w.HistoryOpts{})) {
		ingest(t, s, event.KindHistory, p)
	}

	target := w.FreshDB(t, "vorneo")
	applied, skipped, err := All(bg, src, target)
	if err != nil {
		t.Fatal(err)
	}
	if applied != 7 || skipped != 0 {
		t.Errorf("applied %d, skipped %d", applied, skipped)
	}
	for name, q := range tables {
		got, want := rows(t, target, q), rows(t, src, q)
		if len(want) == 0 {
			t.Errorf("%s: the source is empty, the test proves nothing", name)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s differs:\n got %v\nwant %v", name, got, want)
		}
	}
	body, _ := target.Get(bg, "SELECT body, original_body FROM messages WHERE wa_message_id = ?", m.Info.ID)
	if db.Str(body, "body") != "Via LID (diedit)" || db.Str(body, "original_body") != "Via LID" {
		t.Errorf("body %v", body)
	}
	got, _ := target.Get(bg, "SELECT count(*) AS n FROM raw_events WHERE processed_at IS NOT NULL")
	if db.Int(got, "n") != 7 {
		t.Errorf("target raw rows %v", got)
	}
}

// Node: the replay half of "a big history chunk lands in transactions of 10, and replays as a no-op"
func TestBigHistoryReplaysAsANoOp(t *testing.T) {
	src := w.FreshDB(t, "vorneo")
	s := store.New(src, true, "all")
	ts := w.At("2026-10-01T02:00:00Z")
	var msgs []w.Msg
	for i := 0; i < 250; i++ {
		msgs = append(msgs, w.Text(w.DMPN(i%5 == 4), fmt.Sprintf("#%d", i), ts+int64(i)))
	}
	for _, p := range w.HistoryPayloads(t, w.History(msgs, w.HistoryOpts{})) {
		ingest(t, s, event.KindHistory, p)
	}
	target := w.FreshDB(t, "vorneo")
	for round := 0; round < 2; round++ {
		if _, _, err := All(bg, src, target); err != nil {
			t.Fatal(err)
		}
		n, _ := target.Get(bg, "SELECT count(*) AS n FROM messages")
		if db.Int(n, "n") != 250 {
			t.Fatalf("round %d: %d messages", round, db.Int(n, "n"))
		}
	}
	if !reflect.DeepEqual(rows(t, target, tables["chats"]), rows(t, src, tables["chats"])) {
		t.Error("chats differ")
	}
}

// New: Baileys rows stay in raw_events and are skipped, not applied.
func TestReplaySkipsBaileysRows(t *testing.T) {
	src := w.FreshDB(t, "vorneo")
	s := store.New(src, true, "all")
	ts := w.At("2026-11-13T01:00:00Z")
	baileys := func(kind string) {
		if _, err := src.Run(bg, "INSERT INTO raw_events (kind, received_at, payload, processed_at) VALUES (?, 1, '{}', 1)", kind); err != nil {
			t.Fatal(err)
		}
	}
	ingest(t, s, event.KindMessage, w.Text(w.DMPN(false), "Satu", ts).Payload(t))
	baileys("messages.upsert")
	baileys("messaging-history.set")
	ingest(t, s, event.KindMessage, w.Text(w.DMPN(false), "Dua", ts+1).Payload(t))
	baileys("contacts.upsert")

	target := w.FreshDB(t, "vorneo")
	applied, skipped, err := All(bg, src, target)
	if err != nil {
		t.Fatal(err)
	}
	if applied != 2 || skipped != 3 {
		t.Errorf("applied %d, skipped %d", applied, skipped)
	}
	n, _ := target.Get(bg, "SELECT count(*) AS n FROM messages")
	if db.Int(n, "n") != 2 {
		t.Errorf("messages %v", n)
	}
}
