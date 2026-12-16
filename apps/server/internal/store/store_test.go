package store

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/proto/waWeb"

	"github.com/zakiego/wa-hub/internal/db"
	"github.com/zakiego/wa-hub/internal/event"
	w "github.com/zakiego/wa-hub/internal/watest"
)

/* ------------------------------------------------- needs-reply state (store.test.ts) */

// Node: "an inbound message waits, the echo of a reply clears it"
func TestInboundWaitsAndTheEchoClearsIt(t *testing.T) {
	f := fresh(t)
	t1 := w.At("2026-11-13T01:00:00Z")
	f.live(w.Text(w.DMPN(false), "Rumah di Banjarbaru masih ada?", t1), w.Text(w.DMPN(false), "Harga nego?", t1+60))
	c := f.onlyChat()
	eq(t, "needs_reply", db.Int(c, "needs_reply"), 1)
	eq(t, "awaiting_since", intP(c, "awaiting_since"), any(t1*1000))
	eq(t, "unanswered_count", db.Int(c, "unanswered_count"), 2)

	f.live(w.Text(w.DMPN(true), "Masih, Pak. Bisa survei besok?", t1+600))
	c = f.onlyChat()
	eq(t, "needs_reply", db.Int(c, "needs_reply"), 0)
	eq(t, "awaiting_since", intP(c, "awaiting_since"), nil)
	eq(t, "unanswered_count", db.Int(c, "unanswered_count"), 0)
	eq(t, "last_direction", db.Str(c, "last_direction"), "out")
	eq(t, "origin of the echo", db.Str(f.get("SELECT origin FROM messages WHERE direction = 'out'"), "origin"), "phone_app")
	eq(t, "origin of the inbound", db.Str(f.get("SELECT origin FROM messages WHERE direction = 'in' LIMIT 1"), "origin"), "customer")
}

// Node: "an echo older than the waiting message doesn't clear it (out of order)"
func TestOlderEchoDoesNotClear(t *testing.T) {
	f := fresh(t)
	ts := w.At("2026-11-13T01:00:00Z")
	f.live(w.Text(w.DMPN(false), "Halo", ts+300), w.Text(w.DMPN(true), "Selamat pagi", ts))
	c := f.onlyChat()
	eq(t, "needs_reply", db.Int(c, "needs_reply"), 1)
	eq(t, "awaiting_since", intP(c, "awaiting_since"), any((ts+300)*1000))
}

// Node: "a late echo answers only what came before it"
func TestLateEchoAnswersOnlyWhatCameBefore(t *testing.T) {
	f := fresh(t)
	ts := w.At("2026-11-13T01:00:00Z")
	f.live(w.Text(w.DMPN(false), "Pertanyaan 1", ts), w.Text(w.DMPN(false), "Pertanyaan 3", ts+300), w.Text(w.DMPN(true), "Jawaban 2", ts+120))
	c := f.onlyChat()
	eq(t, "needs_reply", db.Int(c, "needs_reply"), 1)
	eq(t, "awaiting_since", intP(c, "awaiting_since"), any((ts+300)*1000))
	eq(t, "unanswered_count", db.Int(c, "unanswered_count"), 1)
}

// Node: "history replay lands on the right state, whatever order the chunk came in"
func TestHistoryLandsOnTheRightState(t *testing.T) {
	f := fresh(t)
	ts := w.At("2026-10-01T02:00:00Z")
	f.history(w.History([]w.Msg{
		w.Text(w.DMPN(false), "Ada tanah di Liang Anggang?", ts),
		w.Text(w.DMPN(true), "Ada, Pak, 2 kavling", ts+100),
		w.Text(w.DMPN(false), "Kirim lokasinya", ts+200),
		w.Text(w.Key{Chat: w.OtherPNJID}, "Terima kasih", ts+50),
		w.Text(w.Key{Chat: w.OtherPNJID, FromMe: true}, "Sama-sama", ts+60),
	}, w.HistoryOpts{Progress: progress(100)}))
	all := f.chats()
	if len(all) != 2 {
		t.Fatalf("got %d chats", len(all))
	}
	a, b := all[0], all[1]
	if db.Str(a, "wa_id") != w.CustomerPN {
		a, b = b, a
	}
	eq(t, "a wa_id", db.Str(a, "wa_id"), w.CustomerPN)
	eq(t, "a needs_reply", db.Int(a, "needs_reply"), 1)
	eq(t, "a awaiting_since", intP(a, "awaiting_since"), any((ts+200)*1000))
	eq(t, "b wa_id", db.Str(b, "wa_id"), w.OtherPN)
	eq(t, "b needs_reply", db.Int(b, "needs_reply"), 0)
	acct := f.get("SELECT history_sync, history_messages FROM accounts")
	eq(t, "history_sync", db.Str(acct, "history_sync"), "done")
	eq(t, "history_messages", db.Int(acct, "history_messages"), 5)
	origins := f.all("SELECT DISTINCT origin FROM messages")
	if len(origins) != 1 || db.Str(origins[0], "origin") != "history" {
		t.Errorf("origins %v", origins)
	}
}

// Node: "a new inbound reopens a chat marked done; an old one from history doesn't"
func TestNewInboundReopensDoneOldDoesNot(t *testing.T) {
	f := fresh(t)
	ts := w.At("2026-11-13T01:00:00Z")
	f.live(w.Text(w.DMPN(false), "Ok makasih", ts))
	f.run("UPDATE chats SET state = 'done', state_at = ?", (ts+60)*1000)

	f.history(w.History([]w.Msg{w.Text(w.DMPN(false), "Pesan lama", ts-3600)}, w.HistoryOpts{SyncType: waHistorySync.HistorySync_ON_DEMAND.Enum()}))
	eq(t, "state after an old message", db.Str(f.onlyChat(), "state"), "done")

	f.live(w.Text(w.DMPN(false), "Eh, satu lagi", ts+120))
	c := f.onlyChat()
	eq(t, "state", db.Str(c, "state"), "open")
	eq(t, "needs_reply", db.Int(c, "needs_reply"), 1)
}

// Node: "snoozed chats keep their snooze when a message arrives"
func TestSnoozedStaysSnoozed(t *testing.T) {
	f := fresh(t)
	ts := w.At("2026-11-13T01:00:00Z")
	f.live(w.Text(w.DMPN(false), "Halo", ts))
	f.run("UPDATE chats SET state = 'snoozed', state_at = ?, snoozed_until = ?", (ts+10)*1000, (ts+7200)*1000)
	f.live(w.Text(w.DMPN(false), "Halo lagi", ts+60))
	c := f.onlyChat()
	eq(t, "state", db.Str(c, "state"), "snoozed")
	eq(t, "unanswered_count", db.Int(c, "unanswered_count"), 2)
}

// Node: "groups are stored but never wait for a reply"
func TestGroupsNeverWait(t *testing.T) {
	f := fresh(t)
	ts := w.At("2026-11-13T01:00:00Z")
	f.live(w.Text(w.Key{Chat: w.Group, Participant: w.CustomerLIDJID, ParticipantAlt: w.CustomerPNJID}, "Info rumah subsidi", ts))
	c := f.onlyChat()
	eq(t, "kind", db.Str(c, "kind"), "group")
	eq(t, "needs_reply", db.Int(c, "needs_reply"), 0)
	eq(t, "sender_jid", db.Str(f.get("SELECT sender_jid FROM messages"), "sender_jid"), w.CustomerLIDJID)
	// The participant's pair is learned from the key.
	eq(t, "lid_map", db.Str(f.get("SELECT pn FROM lid_map WHERE lid = ?", w.CustomerLID), "pn"), w.CustomerPN)
}

// Node: "a customer's reaction doesn't wait; the business's reaction answers"
func TestReactions(t *testing.T) {
	f := fresh(t)
	ts := w.At("2026-11-13T01:00:00Z")
	q := w.Text(w.DMPN(true), "Ini fotonya", ts)
	f.live(q, w.Reaction(w.DMPN(false), q.Info.ID, "👍", ts+30))
	eq(t, "after the customer's reaction", db.Int(f.onlyChat(), "needs_reply"), 0)

	ask := w.Text(w.DMPN(false), "Lokasinya di mana?", ts+60)
	f.live(ask)
	eq(t, "after the question", db.Int(f.onlyChat(), "needs_reply"), 1)
	f.live(w.Reaction(w.DMPN(true), ask.Info.ID, "🙏", ts+90))
	eq(t, "after the business's reaction", db.Int(f.onlyChat(), "needs_reply"), 0)
}

// Node: "a revoked inbound message no longer waits, and stays visible"
func TestRevokedInboundStopsWaiting(t *testing.T) {
	f := fresh(t)
	ts := w.At("2026-11-13T01:00:00Z")
	m := w.Text(w.DMPN(false), "Salah kirim", ts)
	f.live(m, w.Revoke(w.DMPN(false), m.Info.ID, ts+20))
	eq(t, "needs_reply", db.Int(f.onlyChat(), "needs_reply"), 0)
	r := f.get("SELECT body, revoked_at FROM messages")
	eq(t, "body", db.Str(r, "body"), "Salah kirim")
	eq(t, "revoked_at", db.Int(r, "revoked_at"), (ts+20)*1000)
}

/* ------------------------------------------------------ LID addressing (store.test.ts) */

// Node: "a LID chat with remoteJidAlt goes straight to the phone chat"
func TestLIDChatWithAltGoesToThePhoneChat(t *testing.T) {
	f := fresh(t)
	ts := w.At("2026-11-13T01:00:00Z")
	f.live(w.Text(w.DMPN(false), "Dari nomor", ts), w.Text(w.DMLID(false, true), "Dari LID", ts+10))
	c := f.onlyChat()
	eq(t, "wa_id", db.Str(c, "wa_id"), w.CustomerPN)
	eq(t, "lid", db.Str(c, "lid"), w.CustomerLID)
	eq(t, "jid", db.Str(c, "jid"), w.CustomerPNJID)
}

// Node: "a LID chat folds into the phone chat when the mapping arrives late"
func TestLIDChatFoldsWhenTheMappingArrives(t *testing.T) {
	f := fresh(t)
	ts := w.At("2026-11-13T01:00:00Z")
	f.live(w.Text(w.DMLID(false, false), "Pesan via LID", ts), w.Text(w.DMPN(true), "Balasan ke nomor", ts+60))
	if n := len(f.chats()); n != 2 {
		t.Fatalf("got %d chats", n)
	}
	f.run("UPDATE chats SET state = 'done', state_at = ? WHERE lid = ?", NOW, w.CustomerLID)

	f.json(event.KindLIDMapping, event.LIDMapping{LID: w.CustomerLIDJID, PN: w.CustomerPNJID})
	c := f.onlyChat()
	eq(t, "wa_id", db.Str(c, "wa_id"), w.CustomerPN)
	eq(t, "lid", db.Str(c, "lid"), w.CustomerLID)
	eq(t, "the reply on the phone chat answers the LID message", db.Int(c, "needs_reply"), 0)
	eq(t, "the newer triage state survives the merge", db.Str(c, "state"), "done")
	eq(t, "messages", f.n("SELECT count(*) AS n FROM messages WHERE chat_id = ?", db.Int(c, "id")), 2)
}

// Node: "a LID-only chat becomes a phone chat when its number turns up"
func TestLIDOnlyChatBecomesAPhoneChat(t *testing.T) {
	f := fresh(t)
	f.live(w.Text(w.DMLID(false, false), "Halo", w.At("2026-11-13T01:00:00Z")))
	eq(t, "jid before", db.Str(f.onlyChat(), "jid"), w.CustomerLIDJID)
	f.json(event.KindContact, event.Contact{JID: w.CustomerLIDJID, PN: w.CustomerPNJID, FullName: "Pak Uji (kontak HP)"})
	eq(t, "jid after", db.Str(f.onlyChat(), "jid"), w.CustomerPNJID)
	eq(t, "saved_name", db.Str(f.get("SELECT saved_name FROM contacts WHERE wa_id = ?", w.CustomerPN), "saved_name"), "Pak Uji (kontak HP)")
}

// New: Node left external_refs on the folded chat (fact 9).
func TestMergeCarriesExternalRefs(t *testing.T) {
	f := fresh(t)
	ts := w.At("2026-11-13T01:00:00Z")
	f.live(w.Text(w.DMLID(false, false), "Via LID", ts), w.Text(w.DMPN(true), "Via nomor", ts+60))
	lidChat := db.Int(f.get("SELECT id FROM chats WHERE lid = ?", w.CustomerLID), "id")
	pnChat := db.Int(f.get("SELECT id FROM chats WHERE wa_id = ?", w.CustomerPN), "id")
	ins := "INSERT INTO external_refs (chat_id, system, ref, actor, created_at) VALUES (?, 'vorneo', ?, 'test', 1)"
	f.run(ins, lidChat, "deal-1")
	f.run(ins, lidChat, "deal-2")
	f.run(ins, pnChat, "deal-2")
	f.run("INSERT INTO chat_events (chat_id, kind, body, actor, created_at) VALUES (?, 'note', 'catatan', 'test', 1)", lidChat)

	f.json(event.KindLIDMapping, event.LIDMapping{LID: w.CustomerLID, PN: w.CustomerPN})
	c := f.onlyChat()
	eq(t, "the phone chat is kept", db.Int(c, "id"), pnChat)
	refs := f.all("SELECT chat_id, ref FROM external_refs ORDER BY ref")
	if len(refs) != 2 || db.Str(refs[0], "ref") != "deal-1" || db.Int(refs[0], "chat_id") != pnChat || db.Int(refs[1], "chat_id") != pnChat {
		t.Errorf("refs %v", refs)
	}
	eq(t, "notes move", f.n("SELECT count(*) AS n FROM chat_events WHERE chat_id = ?", pnChat), 1)
}

/* ------------------------------------- edits, media, idempotency (store.test.ts) */

// Node: "an edit keeps the original, even when it arrives before its target"
func TestEditBeforeItsTarget(t *testing.T) {
	f := fresh(t)
	ts := w.At("2026-11-13T01:00:00Z")
	k := w.DMPN(false).WithID(w.NextID())
	edit := w.Edit(w.DMPN(false), k.ID, "Harga 450 juta", ts+30)
	f.live(edit, w.Text(k, "Harga 405 juta", ts))
	m := f.get("SELECT body, original_body, edited_at FROM messages")
	eq(t, "body", db.Str(m, "body"), "Harga 450 juta")
	eq(t, "original_body", db.Str(m, "original_body"), "Harga 405 juta")
	eq(t, "edited_at", db.Int(m, "edited_at"), (ts+30)*1000)
	eq(t, "pending patches", f.n("SELECT count(*) AS n FROM pending_patches"), 0)
	// The same edit again changes nothing.
	f.live(w.Edit(w.DMPN(false), k.ID, "Harga 450 juta", ts+30))
	eq(t, "original_body again", db.Str(f.get("SELECT original_body FROM messages"), "original_body"), "Harga 405 juta")
}

// Node: "search follows edits"
func TestSearchFollowsEdits(t *testing.T) {
	f := fresh(t)
	ts := w.At("2026-11-13T01:00:00Z")
	m := w.Text(w.DMPN(false), "Rumah dijual di Landasan Ulin", ts)
	f.live(m, w.Edit(w.DMPN(false), m.Info.ID, "Ruko disewakan di Landasan Ulin", ts+5))
	hits := func(q string) int64 {
		return f.n("SELECT count(*) AS n FROM messages_fts WHERE messages_fts MATCH ?", q)
	}
	eq(t, "ruko", hits("ruko"), 1)
	eq(t, "rumah", hits("rumah"), 0)
}

// Node: "media rows queue with live first, voice notes flagged"
func TestMediaQueuesLiveFirst(t *testing.T) {
	f := fresh(t)
	ts := w.At("2026-11-13T01:00:00Z")
	f.history(w.History([]w.Msg{w.Image(w.DMPN(false), "Tampak depan", ts-86400)}, w.HistoryOpts{}))
	r := f.ingest(event.KindMessage, w.Voice(w.DMPN(false), ts).Payload(t))
	if len(r.Media) != 1 {
		t.Errorf("live voice note queued %d media", len(r.Media))
	}
	rows := f.all("SELECT kind, priority, voice_note, status, bytes FROM media ORDER BY priority")
	got := fmt.Sprint(rows)
	want := "[map[bytes:22100 kind:audio priority:0 status:pending voice_note:1] map[bytes:48213 kind:image priority:1 status:pending voice_note:0]]"
	eq(t, "media", got, want)
}

// Node: "the same message twice is one row". The first copy is seeded the way
// Baileys wrote it, so a message whatsmeow's pairing sync brings again is
// skipped, not doubled.
func TestTheSameMessageTwiceIsOneRow(t *testing.T) {
	f := fresh(t)
	msg := w.Text(w.DMPN(false), "Halo", w.At("2026-11-13T01:00:00Z"))
	f.live(msg)
	f.ingest(event.KindMessage, msg.Payload(t))
	f.history(w.History([]w.Msg{msg}, w.HistoryOpts{}))
	eq(t, "messages", f.n("SELECT count(*) AS n FROM messages"), 1)
	eq(t, "unanswered_count", db.Int(f.onlyChat(), "unanswered_count"), 1)

	// A Baileys row first, by hand.
	g := fresh(t)
	baileys := w.Text(w.DMPN(false), "Dari Baileys", w.At("2026-11-13T01:00:00Z"))
	g.run(`INSERT INTO raw_events (id, kind, received_at, payload, processed_at) VALUES (1, 'messaging-history.set', 1, '{"messages":[]}', 1)`)
	g.run(`INSERT INTO chats (id, account_id, kind, jid, wa_id, created_at) VALUES (1, 'vorneo', 'dm', ?, ?, 1)`, w.CustomerPNJID, w.CustomerPN)
	g.run(`INSERT INTO messages (account_id, chat_id, wa_message_id, direction, origin, type, body, sent_at, received_at, raw_event_id)
	       VALUES ('vorneo', 1, ?, 'in', 'history', 'text', 'Dari Baileys', ?, 1, 1)`, baileys.Info.ID, baileys.Info.TimestampMs)
	r := g.ingest(event.KindMessage, baileys.Payload(t))
	eq(t, "skipped", r.Skipped, 1)
	r = g.history(w.History([]w.Msg{baileys}, w.HistoryOpts{}))
	eq(t, "skipped from history", r.Skipped, 1)
	eq(t, "messages", g.n("SELECT count(*) AS n FROM messages"), 1)
	eq(t, "raw_event_id kept", db.Int(g.get("SELECT raw_event_id FROM messages"), "raw_event_id"), 1)
	eq(t, "chats", g.n("SELECT count(*) AS n FROM chats"), 1)
}

// Node: "statuses and newsletters are skipped"
func TestStatusesAndNewslettersAreSkipped(t *testing.T) {
	f := fresh(t)
	ts := w.At("2026-11-13T01:00:00Z")
	f.live(w.Text(w.Key{Chat: "status@broadcast"}, "story", ts), w.Text(w.Key{Chat: "1203630000@newsletter"}, "news", ts))
	eq(t, "chats", len(f.chats()), 0)
	eq(t, "raw rows still kept", f.n("SELECT count(*) AS n FROM raw_events WHERE processed_at IS NOT NULL"), 2)
}

// Node: "a big history chunk lands in transactions of 10" (the replay half is in internal/replay)
func TestBigHistoryChunkLandsInTransactionsOfTen(t *testing.T) {
	f := fresh(t)
	ts := w.At("2026-10-01T02:00:00Z")
	var msgs []w.Msg
	for i := 0; i < 250; i++ {
		msgs = append(msgs, w.Text(w.DMPN(i%5 == 4), fmt.Sprintf("#%d", i), ts+int64(i)))
	}
	h := w.History(msgs, w.HistoryOpts{Progress: progress(100)})
	h.Conversations[0].Name = nil
	before := f.db.txs.Load()
	first := f.history(h)
	eq(t, "inserted", first.Inserted, 250)
	eq(t, "transactions", f.db.txs.Load()-before, int64(250/TxMessages))
	eq(t, "messages", f.n("SELECT count(*) AS n FROM messages"), 250)
	eq(t, "the chat is derived from the last chunk too", db.Str(f.onlyChat(), "last_direction"), "out")

	again := f.history(h)
	eq(t, "inserted again", again.Inserted, 0)
	eq(t, "skipped again", again.Skipped, 250)
	eq(t, "messages again", f.n("SELECT count(*) AS n FROM messages"), 250)
	raw := f.all("SELECT processed_at FROM raw_events")
	eq(t, "raw rows", len(raw), 2)
	for _, r := range raw {
		if r["processed_at"] == nil {
			t.Error("a raw row is unprocessed")
		}
	}
}

// Node: "events fired without waiting apply one at a time". Arrival order
// across goroutines is the socket worker's job (D7); the store's part is
// that concurrent calls never interleave.
func TestConcurrentIngestsDoNotInterleave(t *testing.T) {
	f := fresh(t)
	ts := w.At("2026-11-13T01:00:00Z")
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			m := w.Text(w.Key{Chat: fmt.Sprintf("62800000%05d@s.whatsapp.net", i)}, "Halo", ts+int64(i))
			if _, err := f.store.Ingest(bg, event.KindMessage, m.Payload(t), NOW); err != nil {
				t.Error(err)
			}
		}(i)
	}
	wg.Wait()
	eq(t, "chats", f.n("SELECT count(*) AS n FROM chats"), 20)
	eq(t, "raw rows", f.n("SELECT count(*) AS n FROM raw_events WHERE processed_at IS NOT NULL"), 20)
}

// A failed apply keeps the raw row with its error, for replay.
func TestFailedApplyKeepsTheRawRow(t *testing.T) {
	f := fresh(t)
	if _, err := f.store.Ingest(bg, event.KindMessage, []byte(`{"info":`), NOW); err == nil {
		t.Fatal("want an error")
	}
	r := f.get("SELECT processed_at, error FROM raw_events")
	if r["processed_at"] != nil || db.Str(r, "error") == "" {
		t.Errorf("raw row %v", r)
	}
}

// A4: the store never calls its DB from inside one of its own transactions.
// strictDB fails every test above on the first such call; this one also runs
// a mixed workload on the bare file DB under a deadline, which would hang on
// the DB's mutex instead.
func TestStoreNeverCallsTheDBInsideItsOwnTx(t *testing.T) {
	d := w.FreshDB(t, "vorneo")
	s := New(d, true, "all")
	done := make(chan error, 1)
	go func() {
		ts := w.At("2026-11-13T01:00:00Z")
		steps := [][2]any{}
		m := w.Text(w.DMLID(false, false), "Via LID", ts)
		steps = append(steps,
			[2]any{event.KindMessage, m.Payload(t)},
			[2]any{event.KindMessage, w.Edit(w.DMLID(false, false), m.Info.ID, "Diedit", ts+1).Payload(t)},
			[2]any{event.KindMessage, w.Image(w.DMPN(true), "Foto", ts+2).Payload(t)},
			[2]any{event.KindContact, mustEncode(event.Contact{JID: w.CustomerPNJID, FullName: "Pak Uji"})},
			[2]any{event.KindLIDMapping, mustEncode(event.LIDMapping{LID: w.CustomerLIDJID, PN: w.CustomerPNJID})},
		)
		for _, p := range w.HistoryPayloads(t, w.History([]w.Msg{w.Text(w.DMPN(false), "Lama", ts-100)}, w.HistoryOpts{Mappings: [][2]string{{w.CustomerLIDJID, w.CustomerPNJID}}})) {
			steps = append(steps, [2]any{event.KindHistory, p})
		}
		for _, st := range steps {
			if _, err := s.Ingest(bg, st[0].(string), st[1].([]byte), NOW); err != nil {
				done <- err
				return
			}
		}
		if _, err := s.ResolveChat(bg, normalizeRef(), NOW); err != nil {
			done <- err
			return
		}
		done <- s.RefreshChat(bg, 1)
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the store deadlocked: it called the DB from inside its own Tx")
	}
}

func mustEncode(v any) []byte {
	b, err := event.Encode(v)
	if err != nil {
		panic(err)
	}
	return b
}

// A bootstrap blob can carry thousands of LID pairs and push names. They go in
// transactions of TxMessages, before the messages, so no one transaction runs
// past Lumbung's 60 s limit.
func TestHistoryPairsAndNamesLandInTransactionsOfTen(t *testing.T) {
	f := fresh(t)
	ts := w.At("2026-10-01T02:00:00Z")
	var opts w.HistoryOpts
	for i := 0; i < 25; i++ {
		opts.Mappings = append(opts.Mappings, [2]string{fmt.Sprintf("1900000%05d@lid", i), fmt.Sprintf("6281000%05d@s.whatsapp.net", i)})
		opts.Pushes = append(opts.Pushes, [2]string{fmt.Sprintf("6281000%05d@s.whatsapp.net", i), fmt.Sprintf("Push %d", i)})
	}
	h := w.History([]w.Msg{w.Text(w.DMPN(false), "Lama", ts)}, opts)
	h.Conversations[0].Name = nil
	before := f.db.txs.Load()
	r := f.history(h)
	eq(t, "inserted", r.Inserted, 1)
	// 50 steps in 5 transactions, then 1 for the message.
	eq(t, "transactions", f.db.txs.Load()-before, int64(50/TxMessages+1))
	eq(t, "lid_map", f.n("SELECT count(*) AS n FROM lid_map"), 25)
	eq(t, "push names", f.n("SELECT count(*) AS n FROM contacts WHERE profile_name LIKE 'Push %'"), 25)
}

// A re-pair resends the whole history, and a restart applies the current chunk
// from its start. Messages already stored are skipped by one lookup, so the
// chunk costs one transaction (its progress) instead of one per ten messages.
func TestKnownHistoryMessagesCostNoTransactions(t *testing.T) {
	f := fresh(t)
	ts := w.At("2026-10-01T02:00:00Z")
	var msgs []w.Msg
	for i := 0; i < 450; i++ {
		msgs = append(msgs, w.Text(w.DMPN(false), fmt.Sprintf("#%d", i), ts+int64(i)))
	}
	f.history(w.History(msgs[:400], w.HistoryOpts{}))

	h := w.History(msgs, w.HistoryOpts{Progress: progress(100)})
	h.Conversations[0].Name = nil
	before := f.db.txs.Load()
	r := f.history(h)
	eq(t, "inserted", r.Inserted, 50)
	eq(t, "skipped", r.Skipped, 400)
	eq(t, "transactions", f.db.txs.Load()-before, int64(50/TxMessages))
	eq(t, "messages", f.n("SELECT count(*) AS n FROM messages"), 450)

	before = f.db.txs.Load()
	r = f.history(h)
	eq(t, "skipped again", r.Skipped, 450)
	eq(t, "only the progress transaction", f.db.txs.Load()-before, int64(1))
}

// A known message the resend says was revoked still gets marked.
func TestKnownMessageRevokedInHistoryIsMarked(t *testing.T) {
	f := fresh(t)
	msg := w.Text(w.DMPN(false), "Halo", w.At("2026-11-13T01:00:00Z"))
	f.live(msg)
	h := w.History([]w.Msg{msg}, w.HistoryOpts{})
	stub := h.Conversations[0].Messages[0].Message
	stub.Message = nil
	stub.MessageStubType = waWeb.WebMessageInfo_REVOKE.Enum()
	f.history(h)
	if f.get("SELECT revoked_at FROM messages")["revoked_at"] == nil {
		t.Error("the known message wasn't marked revoked")
	}
}

// The heartbeat doesn't wait for the store's turn: a history chunk can hold it
// for an hour, and the health route would call the ingest stale.
func TestHeartbeatDoesNotWaitForTheStore(t *testing.T) {
	f := fresh(t)
	f.store.mu.Lock()
	defer f.store.mu.Unlock()
	done := make(chan error, 1)
	go func() { done <- f.store.Heartbeat(bg, NOW) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the heartbeat waited for the store's turn")
	}
	eq(t, "heartbeat_at", db.Int(f.get("SELECT heartbeat_at FROM health"), "heartbeat_at"), NOW)
}
