package queries

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"google.golang.org/protobuf/proto"

	"github.com/zakiego/wa-hub/internal/db"
	"github.com/zakiego/wa-hub/internal/event"
	"github.com/zakiego/wa-hub/internal/store"
	w "github.com/zakiego/wa-hub/internal/watest"
)

// NOW is 14:00 WITA.
var NOW = time.Date(2026, 11, 13, 6, 0, 0, 0, time.UTC).UnixMilli()

var bg = context.Background()

type fix struct {
	t     *testing.T
	db    db.DB
	store *store.Store
}

func setup(t *testing.T, account, media string) *fix {
	d := w.FreshDB(t, account)
	return &fix{t: t, db: d, store: store.New(d, true, media)}
}

func (f *fix) live(msgs ...w.Msg) {
	f.t.Helper()
	for _, m := range msgs {
		if _, err := f.store.Ingest(bg, event.KindMessage, m.Payload(f.t), NOW); err != nil {
			f.t.Fatal(err)
		}
	}
}

func (f *fix) history(msgs ...w.Msg) {
	f.t.Helper()
	for _, p := range w.HistoryPayloads(f.t, w.History(msgs, w.HistoryOpts{})) {
		if _, err := f.store.Ingest(bg, event.KindHistory, p, NOW); err != nil {
			f.t.Fatal(err)
		}
	}
}

func (f *fix) id(q string, args ...any) int64 {
	f.t.Helper()
	r, err := f.db.Get(bg, q, args...)
	if err != nil || r == nil {
		f.t.Fatalf("%s: %v", q, err)
	}
	return db.Int(r, "id")
}

func (f *fix) list(tab string, limit int, cursor *string) ([]ChatItem, *string) {
	f.t.Helper()
	chats, next, err := ListChats(bg, f.db, f.db.Account(), ListOptions{Tab: tab, Now: NOW, Limit: limit, Cursor: cursor})
	if err != nil {
		f.t.Fatal(err)
	}
	return chats, next
}

func (f *fix) page(chatID int64, o PageOptions) Page {
	f.t.Helper()
	p, err := ChatMessages(bg, f.db, chatID, o)
	if err != nil {
		f.t.Fatal(err)
	}
	return p
}

func dm(pn string, fromMe bool) w.Key { return w.Key{Chat: pn + "@s.whatsapp.net", FromMe: fromMe} }

func bodies(chats []ChatItem) []string {
	var out []string
	for _, c := range chats {
		out = append(out, *c.LastPreview.Body)
	}
	return out
}

func msgBodies(p Page) []string {
	var out []string
	for _, m := range p.Messages {
		out = append(out, *m.Body)
	}
	return out
}

func eq[T comparable](t *testing.T, what string, got, want T) {
	t.Helper()
	if got != want {
		t.Fatalf("%s: got %v, want %v", what, got, want)
	}
}

// Node (api.test.ts): "lists waiting DMs oldest first, never groups, and counts the tabs".
func TestListsWaitingDMsOldestFirst(t *testing.T) {
	f := setup(t, "vorneo", "all")
	f.live(
		w.TextFrom(w.DMPN(false), "Pertama", w.At("2026-11-13T01:00:00Z"), "Bu Rahmah"),
		w.Text(dm("6280000000555", false), "Kedua", w.At("2026-11-13T00:00:00Z")),
		w.Text(w.Key{Chat: w.Group, Participant: "6280000000556@s.whatsapp.net"}, "Grup", w.At("2026-11-13T02:00:00Z")),
	)
	chats, _ := f.list("unanswered", 50, nil)
	eq(t, "order", strings.Join(bodies(chats), ","), "Kedua,Pertama")
	c, err := CountsOf(bg, f.db, "vorneo", NOW)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, "counts", c, Counts{Unanswered: 2, Snoozed: 0, All: 3})
	eq(t, "profile name", *chats[1].ProfileName, "Bu Rahmah")
	all, _ := f.list("all", 50, nil)
	eq(t, "group first", *all[0].Kind, "group")
}

// Node (api.test.ts): "pages the all tab with a cursor".
func TestPagesTheAllTab(t *testing.T) {
	f := setup(t, "vorneo", "all")
	for i := range 5 {
		f.live(w.Text(dm(fmt.Sprintf("628000000070%d", i), false), fmt.Sprintf("m%d", i), w.At("2026-11-13T01:00:00Z")+int64(i)))
	}
	p1, next := f.list("all", 2, nil)
	eq(t, "page 1", strings.Join(bodies(p1), ","), "m4,m3")
	p2, _ := f.list("all", 2, next)
	eq(t, "page 2", strings.Join(bodies(p2), ","), "m2,m1")

	// The unanswered tab pages by offset.
	u1, next := f.list("unanswered", 2, nil)
	eq(t, "offset cursor", *next, "2")
	u2, next := f.list("unanswered", 2, next)
	u3, last := f.list("unanswered", 2, next)
	eq(t, "unanswered pages", len(u1)+len(u2)+len(u3), 5)
	if last != nil {
		t.Fatal("no page after the last")
	}
}

// Node (api.test.ts): "a thread carries edits, revokes, reactions, quotes and media, oldest first".
func TestThreadCarriesEditsRevokesReactionsQuotesMedia(t *testing.T) {
	f := setup(t, "vorneo", "all")
	ts := w.At("2026-11-13T01:00:00Z")
	ask := w.Text(w.DMPN(false), "Harga?", ts)
	replyKey := w.DMPN(true)
	reply := w.Text(replyKey, "", ts+60)
	reply.Message = &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{
		Text:        proto.String("405 jt"),
		ContextInfo: &waE2E.ContextInfo{StanzaID: proto.String(ask.Info.ID)},
	}}
	photo := w.Image(w.DMPN(false), "Depan", ts+90)
	f.live(ask, reply,
		w.Edit(w.DMPN(true), reply.Info.ID, "450 jt", ts+70),
		w.Reaction(w.DMPN(false), reply.Info.ID, "👍", ts+80),
		photo,
		w.Revoke(w.DMPN(false), photo.Info.ID, ts+100),
	)
	p := f.page(f.id("SELECT id FROM chats"), PageOptions{Limit: PageSize})
	eq(t, "the reaction rides on its target", len(p.Messages), 3)
	m1, m2, m3 := p.Messages[0], p.Messages[1], p.Messages[2]
	eq(t, "m1", *m1.Body, "Harga?")
	eq(t, "m2 body", *m2.Body, "450 jt")
	eq(t, "m2 original", *m2.OriginalBody, "405 jt")
	eq(t, "m2 quoted", *m2.Quoted.Body, "Harga?")
	if len(m2.Reactions) != 1 || m2.Reactions[0].Emoji != "👍" || m2.Reactions[0].FromMe || m2.Reactions[0].SenderName != nil {
		t.Fatalf("reactions %+v", m2.Reactions)
	}
	eq(t, "m3 kind", m3.Media.Kind, "image")
	eq(t, "m3 status", m3.Media.Status, "pending")
	eq(t, "m3 revoked", *m3.RevokedAt, (ts+100)*1000)
	eq(t, "m3 body", *m3.Body, "Depan")
	if m1.Reactions == nil || m1.Quoted != nil {
		t.Fatal("reactions is [] and quoted null when there are none")
	}
}

// A reply to a document, an album or a message the normalizer doesn't know carries
// the quoted row's id, type and file name, so a reader can follow it back.
func TestQuotedMediaCarriesIDAndFilename(t *testing.T) {
	f := setup(t, "vorneo", "all")
	ts := w.At("2026-11-13T01:00:00Z")
	doc := w.Text(w.DMPN(false), "", ts)
	doc.Message = &waE2E.Message{DocumentMessage: &waE2E.DocumentMessage{
		FileName:   proto.String("Offer B.pdf"),
		Mimetype:   proto.String("application/pdf"),
		FileLength: proto.Uint64(120000),
		DirectPath: proto.String("/v/doc.enc"),
		MediaKey:   []byte{1, 2, 3},
	}}
	album := w.Text(w.DMPN(false), "", ts+10)
	album.Message = &waE2E.Message{AlbumMessage: &waE2E.AlbumMessage{ExpectedImageCount: proto.Uint32(3)}}
	invite := w.Text(w.DMPN(false), "", ts+15)
	invite.Message = &waE2E.Message{GroupInviteMessage: &waE2E.GroupInviteMessage{}}
	quote := func(id string) *waE2E.ContextInfo { return &waE2E.ContextInfo{StanzaID: proto.String(id)} }
	toDoc := w.Text(w.DMPN(true), "", ts+20)
	toDoc.Message = &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String("Still available?"), ContextInfo: quote(doc.Info.ID)}}
	toAlbum := w.Text(w.DMPN(true), "", ts+30)
	toAlbum.Message = &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String("Land only?"), ContextInfo: quote(album.Info.ID)}}
	toInvite := w.Text(w.DMPN(true), "", ts+35)
	toInvite.Message = &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String("Which group?"), ContextInfo: quote(invite.Info.ID)}}
	toMissing := w.Text(w.DMPN(true), "", ts+40)
	toMissing.Message = &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String("This one"), ContextInfo: quote("NOT-IN-ARCHIVE")}}
	f.live(doc, album, invite, toDoc, toAlbum, toInvite, toMissing)

	p := f.page(f.id("SELECT id FROM chats"), PageOptions{Limit: PageSize})
	eq(t, "messages", len(p.Messages), 7)
	d, a, inv := p.Messages[0], p.Messages[1], p.Messages[2]
	eq(t, "invite type", inv.Type, "unsupported")

	q := p.Messages[3].Quoted
	eq(t, "doc quote id", *q.ID, d.ID)
	eq(t, "doc quote type", *q.Type, "document")
	eq(t, "doc quote filename", *q.Filename, "Offer B.pdf")
	if q.Body != nil {
		t.Fatalf("an uncaptioned document has no body, got %q", *q.Body)
	}

	q = p.Messages[4].Quoted
	eq(t, "album quote id", *q.ID, a.ID)
	eq(t, "album quote type", *q.Type, "album")
	eq(t, "album quote body", *q.Body, "3 photos")

	q = p.Messages[5].Quoted
	eq(t, "unsupported quote id", *q.ID, inv.ID)
	eq(t, "unsupported quote type", *q.Type, "unsupported")
	if q.Filename != nil || q.Body != nil {
		t.Fatal("an unsupported message has no file name or body")
	}

	q = p.Messages[6].Quoted
	eq(t, "missing quote keeps the WhatsApp id", q.WaMessageID, "NOT-IN-ARCHIVE")
	if q.ID != nil || q.Type != nil {
		t.Fatal("a quote of a message not in the archive has no row")
	}
}

// A sender's later reaction replaces theirs, and an empty one removes it.
func TestReactionFold(t *testing.T) {
	f := setup(t, "vorneo", "all")
	ts := w.At("2026-11-13T01:00:00Z")
	msg := w.Text(w.DMPN(false), "Harga?", ts)
	f.live(msg,
		w.Reaction(w.DMPN(true), msg.Info.ID, "👍", ts+1),
		w.Reaction(w.DMPN(true), msg.Info.ID, "❤️", ts+2),
		w.Reaction(w.DMPN(false), msg.Info.ID, "🙏", ts+3),
		w.Reaction(w.DMPN(false), msg.Info.ID, "", ts+4),
	)
	p := f.page(f.id("SELECT id FROM chats"), PageOptions{Limit: 10})
	r := p.Messages[0].Reactions
	if len(r) != 1 || r[0].Emoji != "❤️" || !r[0].FromMe {
		t.Fatalf("%+v", r)
	}
}

// Node (api.test.ts): "pages a long thread backwards".
func TestPagesALongThreadBackwards(t *testing.T) {
	f := setup(t, "vorneo", "all")
	ts := w.At("2026-11-01T01:00:00Z")
	var msgs []w.Msg
	for i := range 250 {
		msgs = append(msgs, w.Text(w.DMPN(false), fmt.Sprintf("#%d", i), ts+int64(i)))
	}
	f.live(msgs...)
	chat := f.id("SELECT id FROM chats")
	p1 := f.page(chat, PageOptions{Limit: PageSize})
	eq(t, "p1 len", len(p1.Messages), 100)
	eq(t, "p1 last", *p1.Messages[99].Body, "#249")
	eq(t, "p1 older", p1.HasOlder, true)
	eq(t, "p1 newer", p1.HasNewer, false)
	p3 := f.page(chat, PageOptions{Before: &p1.Messages[0].ID, Limit: 200})
	eq(t, "p3 len", len(p3.Messages), 150)
	eq(t, "p3 first", *p3.Messages[0].Body, "#0")
	eq(t, "p3 older", p3.HasOlder, false)
	eq(t, "p3 newer", p3.HasNewer, true)

	// A search hit deep in the thread lands mid-page, with room on both sides.
	var hit int64
	for _, m := range p3.Messages {
		if *m.Body == "#40" {
			hit = m.ID
		}
	}
	around := f.page(chat, PageOptions{Around: &hit, Limit: PageSize})
	b := msgBodies(around)
	eq(t, "around first", b[0], "#0")
	eq(t, "around last", b[len(b)-1], "#90")
	eq(t, "around newer", around.HasNewer, true)

	// The dashboard's deferred-media poll: around a message, limit 1, gets that message.
	one := f.page(chat, PageOptions{Around: &hit, Limit: 1})
	if len(one.Messages) != 1 || one.Messages[0].ID != hit {
		t.Fatalf("poll: %v", msgBodies(one))
	}
}

// Node (api.test.ts): "search finds words, prefixes and numbers, and quotes what people type".
func TestSearchWordsPrefixesNumbers(t *testing.T) {
	f := setup(t, "vorneo", "all")
	f.live(
		w.TextFrom(w.DMPN(false), "Rumah dijual di Banjarbaru, SHM", w.At("2026-11-13T01:00:00Z"), "Bu Rahmah"),
		w.Text(w.DMLID(false, false), `Tanah "kavling" OR NOT dekat`, w.At("2026-11-13T01:05:00Z")),
	)
	search := func(q string) SearchResult {
		r, err := Search(bg, f.db, "vorneo", q, 50)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	r := search("rumah banjar")
	eq(t, "hits", len(r.Messages), 1)
	if !strings.Contains(r.Messages[0].Snippet, MarkStart+"Rumah"+MarkEnd) {
		t.Fatalf("snippet %q", r.Messages[0].Snippet)
	}
	eq(t, "tricky", len(search(`"kavling" OR NOT`).Messages), 1)
	eq(t, "by number", len(search("0800-0000-0101").Chats), 1)
	eq(t, "by name", len(search("rahmah").Chats), 1)
	if _, ok := FtsQuery("  "); ok {
		t.Fatal("blank is no query")
	}
	q, _ := FtsQuery(`rumah, "banjar" ｒｕｍａｈ a b c d e f g h`)
	eq(t, "fts", q, `"rumah" "banjar" "rumah" "a" "b" "c" "d" "e"*`)
	empty := search("")
	if empty.Chats == nil || empty.Messages == nil || len(empty.Chats)+len(empty.Messages) != 0 {
		t.Fatalf("empty: %+v", empty)
	}
}

// Node (api.test.ts): "health is ok only with an open socket and a fresh pulse".
func TestHealthNeedsOpenSocketAndFreshPulse(t *testing.T) {
	f := setup(t, "vorneo", "all")
	h := func() Health {
		x, err := HealthOf(bg, f.db, "vorneo", NOW)
		if err != nil {
			t.Fatal(err)
		}
		return x
	}
	eq(t, "nothing yet", h().OK, false)
	f.store.SetSocket(bg, "open", nil, NOW-60_000)
	eq(t, "open", h().OK, true)
	f.store.SetSocket(bg, "open", nil, NOW-20*60_000)
	eq(t, "stale", h().Stale, true)
	f.store.Heartbeat(bg, NOW-2*60_000)
	eq(t, "heartbeat", h().OK, true)
	reason := "logged out"
	f.store.SetSocket(bg, "parked", &reason, NOW)
	eq(t, "parked", h().OK, false)
	eq(t, "detail", *h().Detail, "logged out")
}

// Node (api.test.ts): "status counts media and history".
func TestStatusCountsMediaAndHistory(t *testing.T) {
	f := setup(t, "vorneo", "all")
	f.live(w.Image(w.DMPN(false), "", w.At("2026-11-13T01:00:00Z")))
	s, err := StatusOf(bg, f.db, "vorneo", NOW)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, "pending", s.Media.Pending, 1)
	eq(t, "messages", s.Totals.Messages, 1)
	eq(t, "history", s.Account.HistorySync, "pending")
	eq(t, "avatars pending", s.Totals.AvatarsPending, 1)
	eq(t, "avatars stored", s.Totals.AvatarsStored, 0)
	if s.Totals.DBBytes <= 0 {
		t.Fatal("dbBytes")
	}
}

// New: rawErrors counts rows whose apply failed, not rows recorded and still
// waiting in the ingest's queue.
func TestStatusRawErrorsSkipsQueuedRows(t *testing.T) {
	f := setup(t, "vorneo", "all")
	for _, body := range []string{"queued", "failed"} {
		if _, err := f.store.Record(bg, event.KindMessage, w.Text(w.DMPN(false), body, w.At("2026-11-13T01:00:00Z")).Payload(t), NOW); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.db.Run(bg, "UPDATE raw_events SET error = 'bad payload' WHERE id = (SELECT max(id) FROM raw_events)"); err != nil {
		t.Fatal(err)
	}
	s, err := StatusOf(bg, f.db, "vorneo", NOW)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, "raw events", s.Totals.RawEvents, 2)
	eq(t, "raw errors", s.Totals.RawErrors, 1)
}

// Node (api.test.ts): "a chat item carries its profile photo's key once one is stored".
func TestChatItemCarriesAvatarKey(t *testing.T) {
	f := setup(t, "vorneo", "all")
	f.live(w.Text(w.DMPN(false), "halo", w.At("2026-11-13T01:00:00Z")))
	before, _ := f.list("all", 50, nil)
	if before[0].AvatarKey != nil {
		t.Fatal("no key yet")
	}
	key := "avatars/vorneo/" + strings.Repeat("d", 64)
	f.db.Run(bg, "UPDATE chats SET avatar_key = ?, avatar_at = ?", key, NOW)
	after, _ := f.list("all", 50, nil)
	eq(t, "list", *after[0].AvatarKey, key)
	c, _ := GetChat(bg, f.db, "vorneo", after[0].ID)
	eq(t, "get", *c.AvatarKey, key)
	s, _ := StatusOf(bg, f.db, "vorneo", NOW)
	eq(t, "stored", s.Totals.AvatarsStored, 1)
	eq(t, "pending", s.Totals.AvatarsPending, 0)
}

// Node (isolation.test.ts): "never see each other's chats, messages, search hits or stats".
func TestAccountsNeverSeeEachOther(t *testing.T) {
	v := setup(t, "vorneo", "all")
	p := setup(t, "personal", "all")
	v.live(w.TextFrom(w.DMPN(false), "Rumah di Banjarbaru masih ada?", w.At("2026-11-13T01:00:00Z"), "Bu Rahmah"))
	p.live(w.TextFrom(dm("6280000000777", false), "Jadi makan siang?", w.At("2026-11-13T02:00:00Z"), "Teman"))

	vList, _ := v.list("all", 50, nil)
	pList, _ := p.list("all", 50, nil)
	eq(t, "vorneo", strings.Join(bodies(vList), ","), "Rumah di Banjarbaru masih ada?")
	eq(t, "personal", strings.Join(bodies(pList), ","), "Jadi makan siang?")
	other, _, _ := ListChats(bg, v.db, "personal", ListOptions{Tab: "all", Now: NOW, Limit: 50})
	eq(t, "other id here", len(other), 0)
	c, _ := GetChat(bg, p.db, "personal", vList[0].ID)
	eq(t, "same id there", *c.LastPreview.Body, "Jadi makan siang?")
	if c, _ := GetChat(bg, p.db, "vorneo", vList[0].ID); c != nil {
		t.Fatal("vorneo id against personal's database")
	}
	n := func(d db.DB, account, q string) int {
		r, err := Search(bg, d, account, q, 50)
		if err != nil {
			t.Fatal(err)
		}
		return len(r.Messages)
	}
	eq(t, "makan in vorneo", n(v.db, "vorneo", "makan"), 0)
	eq(t, "makan in personal", n(p.db, "personal", "makan"), 1)
	eq(t, "Banjarbaru in personal", n(p.db, "personal", "Banjarbaru"), 0)
	vc, _ := CountsOf(bg, v.db, "vorneo", NOW)
	pc, _ := CountsOf(bg, p.db, "personal", NOW)
	eq(t, "vorneo counts", vc, Counts{1, 0, 1})
	eq(t, "personal counts", pc, Counts{1, 0, 1})
	vs, _ := StatusOf(bg, v.db, "vorneo", NOW)
	ps, _ := StatusOf(bg, p.db, "personal", NOW)
	eq(t, "raw events", vs.Totals.RawEvents, 1)
	eq(t, "messages", ps.Totals.Messages, 1)
	eq(t, "label", ps.Account.Label, "personal")
}

// Node (isolation.test.ts): "defers media with `on-demand` until someone asks, then puts it first in the queue".
func TestOnDemandMediaWaitsUntilAsked(t *testing.T) {
	f := setup(t, "personal", "on-demand")
	f.history(w.Image(w.DMPN(false), "Foto", w.At("2026-11-13T02:00:00Z")))
	row, _ := f.db.Get(bg, "SELECT id, status, source, priority FROM media")
	eq(t, "status", db.Str(row, "status"), "deferred")
	if row["source"] == nil {
		t.Fatal("the source is kept so it can be fetched later")
	}
	eq(t, "priority", db.Int(row, "priority"), 1)
	id := db.Int(row, "id")
	st, found, err := RequestMedia(bg, f.db, id)
	if err != nil || !found || st != "pending" {
		t.Fatalf("ask: %s %v %v", st, found, err)
	}
	after, _ := f.db.Get(bg, "SELECT status, priority FROM media")
	eq(t, "after", db.Str(after, "status")+fmt.Sprint(db.Int(after, "priority")), "pending0")
	if st, _, _ := RequestMedia(bg, f.db, id); st != "pending" {
		t.Fatal("asking twice changes nothing")
	}
	if _, found, _ := RequestMedia(bg, f.db, 9999); found {
		t.Fatal("no such media")
	}
}

func TestNum(t *testing.T) {
	for in, want := range map[string]float64{"": 0, " 12 ": 12, "1.0": 1, "1e3": 1000, "0x1A": 26, ".5": 0.5, "-3": -3} {
		if got, ok := Num(in); !ok || got != want {
			t.Errorf("Num(%q) = %v %v", in, got, ok)
		}
	}
	for _, in := range []string{"abc", "1.2.3", "-0x1", "1_000", "12px"} {
		if _, ok := Num(in); ok {
			t.Errorf("Num(%q) is NaN", in)
		}
	}
}

func (f *fix) listWith(o ListOptions) []ChatItem {
	f.t.Helper()
	o.Now, o.Limit = NOW, 50
	chats, _, err := ListChats(bg, f.db, f.db.Account(), o)
	if err != nil {
		f.t.Fatal(err)
	}
	return chats
}

func TestSortsAndFiltersTheList(t *testing.T) {
	f := setup(t, "vorneo", "all")
	f.live(
		w.Text(dm("6280000000801", false), "a", w.At("2026-11-13T00:00:00Z")),
		w.Text(dm("6280000000802", false), "b1", w.At("2026-11-13T01:00:00Z")),
		w.Text(dm("6280000000802", false), "b2", w.At("2026-11-13T01:01:00Z")),
		w.Text(dm("6280000000803", false), "c", NOW-10*60_000),
		w.Text(w.Key{Chat: w.Group, Participant: "6280000000556@s.whatsapp.net"}, "g", w.At("2026-11-13T02:00:00Z")),
	)
	order := func(o ListOptions) string { return strings.Join(bodies(f.listWith(o)), ",") }

	eq(t, "unanswered default", order(ListOptions{Tab: "unanswered"}), "a,b2,c")
	eq(t, "unanswered newest", order(ListOptions{Tab: "unanswered", Sort: "newest"}), "c,b2,a")
	eq(t, "unanswered most", order(ListOptions{Tab: "unanswered", Sort: "most"}), "b2,a,c")
	eq(t, "unanswered late", order(ListOptions{Tab: "unanswered", Late: true}), "a,b2")
	eq(t, "unknown sort is the default", order(ListOptions{Tab: "unanswered", Sort: "nope"}), "a,b2,c")

	eq(t, "all recent", order(ListOptions{Tab: "all"}), "c,g,b2,a")
	eq(t, "all oldest", order(ListOptions{Tab: "all", Sort: "oldest"}), "a,b2,g,c")
	eq(t, "all groups", order(ListOptions{Tab: "all", Kind: "group"}), "g")
	eq(t, "all dms oldest", order(ListOptions{Tab: "all", Kind: "dm", Sort: "oldest"}), "a,b2,c")
	// Without saved names, DMs sort by number, ahead of the group.
	eq(t, "all by name", order(ListOptions{Tab: "all", Sort: "name"}), "a,b2,c,g")

	// A non-default order pages by offset.
	p1, next, err := ListChats(bg, f.db, "vorneo", ListOptions{Tab: "all", Sort: "oldest", Now: NOW, Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	eq(t, "offset page 1", strings.Join(bodies(p1), ","), "a,b2")
	p2, _, _ := ListChats(bg, f.db, "vorneo", ListOptions{Tab: "all", Sort: "oldest", Now: NOW, Limit: 2, Cursor: next})
	eq(t, "offset page 2", strings.Join(bodies(p2), ","), "g,c")
}
