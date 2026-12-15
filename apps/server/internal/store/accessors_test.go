package store

import (
	"testing"

	"go.mau.fi/whatsmeow/proto/waHistorySync"

	"github.com/zakiego/wa-hub/internal/db"
	"github.com/zakiego/wa-hub/internal/event"
	w "github.com/zakiego/wa-hub/internal/watest"
)

func TestContactsFoldALIDRowIntoAPhoneRow(t *testing.T) {
	f := fresh(t)
	f.json(event.KindPushName, event.Name{JID: w.CustomerLIDJID, Name: "Uji di WA"})
	f.json(event.KindContact, event.Contact{JID: w.CustomerPNJID, FullName: "Pak Uji"})
	eq(t, "two rows before", f.n("SELECT count(*) AS n FROM contacts"), 2)
	f.json(event.KindLIDMapping, event.LIDMapping{LID: w.CustomerLID, PN: w.CustomerPN})
	rows := f.all("SELECT jid, wa_id, lid, profile_name, saved_name FROM contacts")
	if len(rows) != 1 {
		t.Fatalf("rows %v", rows)
	}
	r := rows[0]
	eq(t, "jid", db.Str(r, "jid"), w.CustomerPNJID)
	eq(t, "lid", db.Str(r, "lid"), w.CustomerLID)
	eq(t, "profile_name", db.Str(r, "profile_name"), "Uji di WA")
	eq(t, "saved_name", db.Str(r, "saved_name"), "Pak Uji")
}

func TestNamesLandInTheirColumns(t *testing.T) {
	f := fresh(t)
	f.json(event.KindPushName, event.Name{JID: w.CustomerPNJID, JIDAlt: w.CustomerLIDJID, Name: "Uji"})
	f.json(event.KindBizName, event.Name{JID: w.CustomerPNJID, Name: "Toko Uji"})
	f.json(event.KindPushName, event.Name{JID: w.CustomerPNJID, Name: ""})
	r := f.get("SELECT profile_name, verified_name, lid FROM contacts")
	eq(t, "profile_name", db.Str(r, "profile_name"), "Uji")
	eq(t, "verified_name", db.Str(r, "verified_name"), "Toko Uji")
	eq(t, "the pair is learned", db.Str(r, "lid"), w.CustomerLID)
}

func TestHistoryCarriesPushNamesMappingsAndTitles(t *testing.T) {
	f := fresh(t)
	ts := w.At("2026-10-01T02:00:00Z")
	f.live(w.Text(w.DMPN(false), "Sudah ada", ts))
	f.history(w.History(
		[]w.Msg{w.Text(w.DMLID(false, false), "Via LID", ts-60), w.Text(w.Key{Chat: w.Group, Participant: w.OtherPNJID}, "Grup", ts-30)},
		w.HistoryOpts{
			Mappings: [][2]string{{w.CustomerLIDJID, w.CustomerPNJID}},
			Pushes:   [][2]string{{"6280000000555@s.whatsapp.net", "Teman"}},
			Names:    map[string]string{w.CustomerLIDJID: "Pak Uji", w.Group: "Arisan"},
		}))
	// The mapping lands before the messages, so the LID message joins the phone chat.
	eq(t, "dm chats", f.n("SELECT count(*) AS n FROM chats WHERE kind = 'dm'"), 1)
	eq(t, "dm title", db.Str(f.get("SELECT title FROM chats WHERE kind = 'dm'"), "title"), "Pak Uji")
	// A title never creates a chat: the group's message comes after it.
	eq(t, "group title", f.get("SELECT title FROM chats WHERE kind = 'group'")["title"], nil)
	eq(t, "push name", db.Str(f.get("SELECT profile_name FROM contacts WHERE wa_id = ?", "6280000000555"), "profile_name"), "Teman")
}

func TestGroupTitleCreatesTheChatOnlyWhenNowIsKnown(t *testing.T) {
	f := fresh(t)
	f.history(w.History(nil, w.HistoryOpts{}))
	h := w.History(nil, w.HistoryOpts{})
	h.Conversations = append(h.Conversations, &waHistorySync.Conversation{ID: strP(w.Group), Name: strP("Dari history")})
	f.history(h)
	eq(t, "no chat from a history title", len(f.chats()), 0)
	f.json(event.KindGroup, event.Group{JID: w.Group, Subject: "Arisan"})
	eq(t, "title", db.Str(f.onlyChat(), "title"), "Arisan")
	f.json(event.KindGroup, event.Group{JID: w.Group, Subject: "Arisan RT 5"})
	eq(t, "renamed", db.Str(f.onlyChat(), "title"), "Arisan RT 5")
	f.json(event.KindGroup, event.Group{JID: w.CustomerPNJID, Subject: "not a group"})
	eq(t, "only groups", len(f.chats()), 1)
}

// Node: the groups.upsert half of "drops group chats when groups are off".
func TestGroupsOffIgnoresTitles(t *testing.T) {
	f := freshWith(t, "quiet", false, "all")
	f.json(event.KindGroup, event.Group{JID: w.Group, Subject: "Arisan"})
	eq(t, "chats", len(f.chats()), 0)
}

func TestNextBackfill(t *testing.T) {
	f := fresh(t)
	ts := w.At("2026-11-13T01:00:00Z")
	f.live(
		w.Text(w.Key{Chat: w.OtherPNJID}, "Lama", ts),
		w.Text(w.DMLID(false, true), "Baru 1", ts+100),
		w.Text(w.DMLID(false, true), "Baru 2", ts+200),
	)
	f.run("INSERT INTO chats (account_id, kind, jid, created_at, last_message_at) VALUES ('vorneo', 'dm', '6280000000999@s.whatsapp.net', 1, ?)", (ts+999)*1000)

	got, err := f.store.NextBackfill(bg, NOW)
	if err != nil || got == nil {
		t.Fatalf("got %v, %v", got, err)
	}
	eq(t, "a DM is asked under its LID", got.JID, w.CustomerLIDJID)
	eq(t, "anchored on the oldest", got.Oldest.SentAt, (ts+100)*1000)
	eq(t, "the empty chat is done", db.Str(f.get("SELECT backfill FROM chats WHERE jid = '6280000000999@s.whatsapp.net'"), "backfill"), "done")

	o, err := f.store.OldestMessage(bg, got.ChatID)
	if err != nil || o == nil || *o != got.Oldest || o.FromMe {
		t.Errorf("oldest %v, %v", o, err)
	}
	due, _ := f.store.BackfillDue(bg, NOW)
	eq(t, "due", due, 2)
}

func TestMarkBackfill(t *testing.T) {
	f := fresh(t)
	f.live(w.Text(w.DMPN(false), "Halo", w.At("2026-11-13T01:00:00Z")))
	id := db.Int(f.onlyChat(), "id")
	state := func() db.Row {
		return f.get("SELECT backfill, backfill_at, backfill_pages, backfill_misses FROM chats")
	}

	if err := f.store.MarkBackfill(bg, id, BackfillOutcome{Older: true, Now: 10}); err != nil {
		t.Fatal(err)
	}
	r := state()
	eq(t, "pages", db.Int(r, "backfill_pages"), 1)
	eq(t, "still pending", db.Str(r, "backfill"), "pending")

	for i := 0; i < 2; i++ {
		f.store.MarkBackfill(bg, id, BackfillOutcome{Now: 20, RetryAt: 500, MaxMisses: 3})
	}
	r = state()
	eq(t, "misses", db.Int(r, "backfill_misses"), 2)
	eq(t, "retry at", db.Int(r, "backfill_at"), 500)
	eq(t, "pending after two misses", db.Str(r, "backfill"), "pending")
	due, _ := f.store.BackfillDue(bg, 499)
	eq(t, "waiting out the retry", due, 0)
	f.store.MarkBackfill(bg, id, BackfillOutcome{Now: 30, RetryAt: 600, MaxMisses: 3})
	eq(t, "done after three misses", db.Str(state(), "backfill"), "done")

	f.run("UPDATE chats SET backfill = 'pending', backfill_misses = 0")
	f.store.MarkBackfill(bg, id, BackfillOutcome{Answered: true, Now: 40})
	r = state()
	eq(t, "answered with nothing older is done", db.Str(r, "backfill"), "done")
	eq(t, "at", db.Int(r, "backfill_at"), 40)
}

func TestNextAvatarPutsNeverAskedChatsFirst(t *testing.T) {
	f := fresh(t)
	ts := w.At("2026-11-13T01:00:00Z")
	f.live(w.Text(w.Key{Chat: w.OtherPNJID}, "Lama", ts), w.Text(w.DMLID(false, true), "Baru", ts+100))
	newer := db.Int(f.get("SELECT id FROM chats WHERE wa_id = ?", w.CustomerPN), "id")
	older := db.Int(f.get("SELECT id FROM chats WHERE wa_id = ?", w.OtherPN), "id")

	got, _ := f.store.NextAvatar(bg, NOW)
	eq(t, "newest first", got.ChatID, newer)
	eq(t, "asked under the LID", got.JID, w.CustomerLIDJID)

	key := "avatars/vorneo/" + "a"
	if err := f.store.SetAvatar(bg, newer, &key, NOW, 0); err != nil {
		t.Fatal(err)
	}
	got, _ = f.store.NextAvatar(bg, NOW)
	eq(t, "never asked beats newer", got.ChatID, older)

	f.store.RetryAvatar(bg, older, NOW+1000)
	f.store.SetAvatar(bg, newer, nil, NOW, NOW+1000)
	got, _ = f.store.NextAvatar(bg, NOW)
	if got != nil {
		t.Errorf("nothing due, got %v", got)
	}
	r := f.get("SELECT avatar_key, avatar_at FROM chats WHERE id = ?", newer)
	eq(t, "no photo", r["avatar_key"], nil)
	eq(t, "asked", db.Int(r, "avatar_at"), NOW)
}

// Fact 10: an on-demand answer doesn't reopen a finished sync.
func TestOnDemandChunkDoesNotReopenAFinishedSync(t *testing.T) {
	f := fresh(t)
	ts := w.At("2026-11-13T01:00:00Z")
	f.history(w.History([]w.Msg{w.Text(w.DMPN(false), "A", ts)}, w.HistoryOpts{SyncType: waHistorySync.HistorySync_INITIAL_BOOTSTRAP.Enum()}))
	eq(t, "running", db.Str(f.get("SELECT history_sync FROM accounts"), "history_sync"), "running")
	if err := f.store.HistoryComplete(bg, NOW); err != nil {
		t.Fatal(err)
	}
	f.history(w.History([]w.Msg{w.Text(w.DMPN(false), "B", ts-60), w.Text(w.DMPN(false), "C", ts-30)}, w.HistoryOpts{SyncType: waHistorySync.HistorySync_ON_DEMAND.Enum()}))
	r := f.get("SELECT history_sync, history_messages FROM accounts")
	eq(t, "still done", db.Str(r, "history_sync"), "done")
	eq(t, "counted", db.Int(r, "history_messages"), 3)
}

func TestHeartbeatOnAnEmptyTable(t *testing.T) {
	f := fresh(t)
	if err := f.store.Heartbeat(bg, 123); err != nil {
		t.Fatal(err)
	}
	r := f.get("SELECT socket, socket_at, heartbeat_at FROM health")
	eq(t, "socket", db.Str(r, "socket"), "unknown")
	eq(t, "heartbeat_at", db.Int(r, "heartbeat_at"), 123)

	detail := "connected"
	if err := f.store.SetSocket(bg, "open", &detail, 200); err != nil {
		t.Fatal(err)
	}
	f.store.Heartbeat(bg, 300)
	r = f.get("SELECT socket, socket_at, heartbeat_at, detail FROM health")
	eq(t, "socket", db.Str(r, "socket"), "open")
	eq(t, "socket_at", db.Int(r, "socket_at"), 200)
	eq(t, "heartbeat keeps the socket", db.Int(r, "heartbeat_at"), 300)
	a := f.get("SELECT status, status_reason, status_at FROM accounts")
	eq(t, "status", db.Str(a, "status"), "open")
	eq(t, "status_reason", db.Str(a, "status_reason"), "connected")
}

func TestSetMeRecordsTheLibrary(t *testing.T) {
	f := fresh(t)
	if err := f.store.SetMe(bg, w.MeJID, ""); err != nil {
		t.Fatal(err)
	}
	f.store.SetMe(bg, "", "190000000000001:12@lid")
	r := f.get("SELECT me_wa_id, me_lid, source FROM accounts")
	eq(t, "me_wa_id", db.Str(r, "me_wa_id"), w.Me)
	eq(t, "me_lid", db.Str(r, "me_lid"), "190000000000001")
	eq(t, "source", db.Str(r, "source"), "whatsmeow")
}
