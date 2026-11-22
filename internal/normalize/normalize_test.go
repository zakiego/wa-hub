package normalize_test

import (
	"encoding/json"
	"testing"

	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"google.golang.org/protobuf/proto"

	"github.com/zakiego/wa-hub/internal/event"
	"github.com/zakiego/wa-hub/internal/normalize"
	w "github.com/zakiego/wa-hub/internal/watest"
)

const now = int64(1_763_010_000_000)

var s = proto.String

func ctx(id string) *waE2E.ContextInfo { return &waE2E.ContextInfo{StanzaID: s(id)} }

// want is what a row checks. Empty fields are not checked unless the field
// name is in nulls.
type want struct {
	kind, typ, body, reason, target, quoted, emoji, reactTo string
	nullBody                                                bool
	at                                                      int64
	revoked                                                 bool
	chat                                                    *normalize.ChatRef
	senderJID, senderName                                   string
	senderPN, senderLID                                     string
	media                                                   string
	voice                                                   bool
	check                                                   func(t *testing.T, o normalize.Out)
}

func inbound(m *waE2E.Message) (event.Info, *waE2E.Message) {
	return event.Info{Chat: w.CustomerPNJID, Sender: w.CustomerPNJID, ID: "ID1", TimestampMs: 1000_000, PushName: "Pembeli Uji"}, m
}

func TestLive(t *testing.T) {
	ts := int64(1000_000)
	rows := []struct {
		name string
		info event.Info
		msg  *waE2E.Message
		want want
	}{
		// normalize.ts:115 text
		{"conversation", infoOf(), &waE2E.Message{Conversation: s("Halo")}, want{kind: "message", typ: "text", body: "Halo", senderName: "Pembeli Uji", senderPN: w.CustomerPN}},
		{"extended text with a quote", infoOf(), &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: s("Ya"), ContextInfo: ctx("Q1")}}, want{typ: "text", body: "Ya", quoted: "Q1"}},
		{"empty text is null", infoOf(), &waE2E.Message{Conversation: s("")}, want{typ: "text", nullBody: true}},
		// normalize.ts:134-153 media
		{"image with caption", infoOf(), &waE2E.Message{ImageMessage: &waE2E.ImageMessage{Caption: s("Depan"), Mimetype: s("image/jpeg"), FileLength: proto.Uint64(48213), Width: proto.Uint32(1280), Height: proto.Uint32(960)}}, want{typ: "image", body: "Depan", media: "image"}},
		{"video", infoOf(), &waE2E.Message{VideoMessage: &waE2E.VideoMessage{Seconds: proto.Uint32(9)}}, want{typ: "video", media: "video", nullBody: true}},
		{"ptv is a video", infoOf(), &waE2E.Message{PtvMessage: &waE2E.VideoMessage{}}, want{typ: "video", media: "video"}},
		{"voice note", infoOf(), &waE2E.Message{AudioMessage: &waE2E.AudioMessage{PTT: proto.Bool(true), Seconds: proto.Uint32(14)}}, want{typ: "audio", media: "audio", voice: true}},
		{"audio file", infoOf(), &waE2E.Message{AudioMessage: &waE2E.AudioMessage{}}, want{typ: "audio", media: "audio"}},
		{"document with caption wrapper", infoOf(), &waE2E.Message{DocumentWithCaptionMessage: &waE2E.FutureProofMessage{Message: &waE2E.Message{DocumentMessage: &waE2E.DocumentMessage{FileName: s("brosur.pdf"), Caption: s("Brosur"), ContextInfo: ctx("Q2")}}}}, want{typ: "document", body: "Brosur", media: "document", quoted: "Q2", check: func(t *testing.T, o normalize.Out) {
			if *o.Message.Media.Filename != "brosur.pdf" {
				t.Error("filename")
			}
		}}},
		{"sticker", infoOf(), &waE2E.Message{StickerMessage: &waE2E.StickerMessage{}}, want{typ: "sticker", media: "sticker"}},
		// normalize.ts:85-92 wrappers
		{"ephemeral", infoOf(), &waE2E.Message{EphemeralMessage: &waE2E.FutureProofMessage{Message: &waE2E.Message{Conversation: s("E")}}}, want{typ: "text", body: "E"}},
		{"view once image inside ephemeral", infoOf(), &waE2E.Message{EphemeralMessage: &waE2E.FutureProofMessage{Message: &waE2E.Message{ViewOnceMessageV2: &waE2E.FutureProofMessage{Message: &waE2E.Message{ImageMessage: &waE2E.ImageMessage{Caption: s("Sekali")}}}}}}, want{typ: "image", body: "Sekali", media: "image"}},
		{"view once v1", infoOf(), &waE2E.Message{ViewOnceMessage: &waE2E.FutureProofMessage{Message: &waE2E.Message{VideoMessage: &waE2E.VideoMessage{}}}}, want{typ: "video"}},
		{"view once v2 extension", infoOf(), &waE2E.Message{ViewOnceMessageV2Extension: &waE2E.FutureProofMessage{Message: &waE2E.Message{AudioMessage: &waE2E.AudioMessage{PTT: proto.Bool(true)}}}}, want{typ: "audio", voice: true}},
		{"device sent echo from the phone", outInfo(), &waE2E.Message{DeviceSentMessage: &waE2E.DeviceSentMessage{DestinationJID: s(w.CustomerPNJID), Message: &waE2E.Message{Conversation: s("Dari HP")}}}, want{typ: "text", body: "Dari HP", check: func(t *testing.T, o normalize.Out) {
			if !o.Message.FromMe || o.Message.SenderName != nil {
				t.Error("an echo is from me and carries no sender name")
			}
		}}},
		// normalize.ts:205-216 protocol messages
		{"revoke", infoOf(), &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{Key: &waCommon.MessageKey{ID: s("T1")}, Type: waE2E.ProtocolMessage_REVOKE.Enum()}}, want{kind: "revoke", target: "T1", at: ts}},
		{"edit with its own time", infoOf(), &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{Key: &waCommon.MessageKey{ID: s("T2")}, Type: waE2E.ProtocolMessage_MESSAGE_EDIT.Enum(), EditedMessage: &waE2E.Message{Conversation: s("Baru")}, TimestampMS: proto.Int64(1_005_000)}}, want{kind: "edit", target: "T2", body: "Baru", at: 1_005_000}},
		{"edit without TimestampMS falls back to the message time", infoOf(), &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{Key: &waCommon.MessageKey{ID: s("T3")}, Type: waE2E.ProtocolMessage_MESSAGE_EDIT.Enum(), EditedMessage: &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: s("Lagi")}}}}, want{kind: "edit", target: "T3", body: "Lagi", at: ts}},
		{"edit wrapped in edited message", infoOf(), &waE2E.Message{EditedMessage: &waE2E.FutureProofMessage{Message: &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{Key: &waCommon.MessageKey{ID: s("T4")}, Type: waE2E.ProtocolMessage_MESSAGE_EDIT.Enum(), EditedMessage: &waE2E.Message{Conversation: s("X")}}}}}, want{kind: "edit", target: "T4", body: "X"}},
		{"other protocol message", infoOf(), &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{Type: waE2E.ProtocolMessage_EPHEMERAL_SETTING.Enum()}}, want{kind: "skip", reason: "protocol 3"}},
		// normalize.ts:254-266 reactions
		{"reaction", infoOf(), &waE2E.Message{ReactionMessage: &waE2E.ReactionMessage{Key: &waCommon.MessageKey{ID: s("T5")}, Text: s("👍")}}, want{typ: "reaction", emoji: "👍", reactTo: "T5", nullBody: true}},
		{"reaction removed is an empty emoji", infoOf(), &waE2E.Message{ReactionMessage: &waE2E.ReactionMessage{Key: &waCommon.MessageKey{ID: s("T5")}}}, want{typ: "reaction", check: func(t *testing.T, o normalize.Out) {
			if o.Message.ReactionEmoji == nil || *o.Message.ReactionEmoji != "" {
				t.Error("want an empty emoji")
			}
		}}},
		// normalize.ts:156-185 the rest
		{"location", infoOf(), &waE2E.Message{LocationMessage: &waE2E.LocationMessage{Name: s("Kantor"), Address: s("Jl. A. Yani"), DegreesLatitude: proto.Float64(-3.4416), DegreesLongitude: proto.Float64(114.83)}}, want{typ: "location", body: "Kantor, Jl. A. Yani (-3.4416, 114.83)"}},
		{"live location", infoOf(), &waE2E.Message{LiveLocationMessage: &waE2E.LiveLocationMessage{DegreesLatitude: proto.Float64(1), DegreesLongitude: proto.Float64(-0.5)}}, want{typ: "location", body: "(1, -0.5)"}},
		{"contact", infoOf(), &waE2E.Message{ContactMessage: &waE2E.ContactMessage{DisplayName: s("Pak A")}}, want{typ: "contacts", body: "Pak A"}},
		{"contacts array", infoOf(), &waE2E.Message{ContactsArrayMessage: &waE2E.ContactsArrayMessage{DisplayName: s("2 kontak"), Contacts: []*waE2E.ContactMessage{{DisplayName: s("A")}, {}, {DisplayName: s("B")}}}}, want{typ: "contacts", body: "A, B"}},
		{"contacts array without names", infoOf(), &waE2E.Message{ContactsArrayMessage: &waE2E.ContactsArrayMessage{DisplayName: s("2 kontak"), Contacts: []*waE2E.ContactMessage{{}}}}, want{typ: "contacts", body: "2 kontak"}},
		{"poll v3", infoOf(), &waE2E.Message{PollCreationMessageV3: &waE2E.PollCreationMessage{Name: s("Survei?"), Options: []*waE2E.PollCreationMessage_Option{{OptionName: s("Sabtu")}, {OptionName: s("Minggu")}}}}, want{typ: "poll", body: "Survei?\n- Sabtu\n- Minggu"}},
		{"buttons", infoOf(), &waE2E.Message{ButtonsMessage: &waE2E.ButtonsMessage{ContentText: s("Pilih")}}, want{typ: "interactive", body: "Pilih"}},
		{"list response", infoOf(), &waE2E.Message{ListResponseMessage: &waE2E.ListResponseMessage{Title: s("Opsi 2")}}, want{typ: "interactive", body: "Opsi 2"}},
		{"buttons response", infoOf(), &waE2E.Message{ButtonsResponseMessage: &waE2E.ButtonsResponseMessage{Response: &waE2E.ButtonsResponseMessage_SelectedDisplayText{SelectedDisplayText: "Ya"}}}, want{typ: "interactive", body: "Ya"}},
		{"interactive body", infoOf(), &waE2E.Message{InteractiveMessage: &waE2E.InteractiveMessage{Body: &waE2E.InteractiveMessage_Body{Text: s("Promo")}}}, want{typ: "interactive", body: "Promo"}},
		// normalize.ts:277-281 plumbing
		{"plumbing only", infoOf(), &waE2E.Message{MessageContextInfo: &waE2E.MessageContextInfo{}, SenderKeyDistributionMessage: &waE2E.SenderKeyDistributionMessage{}}, want{kind: "skip", reason: "plumbing only"}},
		{"album photo", infoOf(), &waE2E.Message{AssociatedChildMessage: &waE2E.FutureProofMessage{Message: &waE2E.Message{ImageMessage: &waE2E.ImageMessage{Caption: s("Kebun"), Mimetype: s("image/jpeg")}}}}, want{typ: "image", body: "Kebun", media: "image"}},
		{"album video", infoOf(), &waE2E.Message{AssociatedChildMessage: &waE2E.FutureProofMessage{Message: &waE2E.Message{VideoMessage: &waE2E.VideoMessage{}}}}, want{typ: "video", media: "video"}},
		{"album header", infoOf(), &waE2E.Message{AlbumMessage: &waE2E.AlbumMessage{ExpectedImageCount: proto.Uint32(3), ExpectedVideoCount: proto.Uint32(1)}}, want{typ: "album", body: "3 photos, 1 video"}},
		{"album of one photo", infoOf(), &waE2E.Message{AlbumMessage: &waE2E.AlbumMessage{ExpectedImageCount: proto.Uint32(1)}}, want{typ: "album", body: "1 photo"}},
		{"album with no counts", infoOf(), &waE2E.Message{AlbumMessage: &waE2E.AlbumMessage{}}, want{typ: "album", nullBody: true}},
		{"unsupported with content", infoOf(), &waE2E.Message{GroupInviteMessage: &waE2E.GroupInviteMessage{}}, want{typ: "unsupported", nullBody: true}},
		{"no content", infoOf(), nil, want{kind: "skip", reason: "no content"}},
		// normalize.ts:99-109 not a chat
		{"status broadcast", withChat("status@broadcast"), &waE2E.Message{Conversation: s("story")}, want{kind: "skip", reason: "not a chat: status@broadcast"}},
		{"newsletter", withChat("1203630000@newsletter"), &waE2E.Message{Conversation: s("news")}, want{kind: "skip", reason: "not a chat: 1203630000@newsletter"}},
		{"no id", event.Info{Chat: w.CustomerPNJID}, &waE2E.Message{Conversation: s("x")}, want{kind: "skip", reason: "no key id"}},
		// normalize.ts:101-105 and :219 addressing
		{"LID chat with the phone as sender alt", event.Info{Chat: w.CustomerLIDJID, Sender: w.CustomerLIDJID, SenderAlt: w.CustomerPNJID, ID: "L1", TimestampMs: ts}, &waE2E.Message{Conversation: s("x")}, want{chat: &normalize.ChatRef{Kind: "dm", PN: w.CustomerPN, LID: w.CustomerLID}}},
		{"from me on a LID chat reads the recipient alt", event.Info{Chat: w.CustomerLIDJID, Sender: w.MeJID, RecipientAlt: w.CustomerPNJID, FromMe: true, ID: "L2", TimestampMs: ts}, &waE2E.Message{Conversation: s("x")}, want{chat: &normalize.ChatRef{Kind: "dm", PN: w.CustomerPN, LID: w.CustomerLID}}},
		{"group sender is the participant, with its pair", event.Info{Chat: w.Group, Sender: w.CustomerLID + ":3@lid", SenderAlt: w.CustomerPNJID, Group: true, ID: "G1", TimestampMs: ts, PushName: "Anggota"}, &waE2E.Message{Conversation: s("x")}, want{chat: &normalize.ChatRef{Kind: "group", JID: w.Group}, senderJID: w.CustomerLIDJID, senderPN: w.CustomerPN, senderLID: w.CustomerLID, senderName: "Anggota"}},
		{"verified name when no push name", event.Info{Chat: w.CustomerPNJID, Sender: w.CustomerPNJID, ID: "V1", TimestampMs: ts, VerifiedName: "Toko"}, &waE2E.Message{Conversation: s("x")}, want{senderName: "Toko"}},
		{"no timestamp falls back to now", event.Info{Chat: w.CustomerPNJID, Sender: w.CustomerPNJID, ID: "N1"}, &waE2E.Message{Conversation: s("x")}, want{check: func(t *testing.T, o normalize.Out) {
			if o.Message.SentAt != now {
				t.Errorf("sentAt %d", o.Message.SentAt)
			}
		}}},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			check(t, normalize.Live(r.info, r.msg, now), r.want)
		})
	}
}

func infoOf() event.Info { i, _ := inbound(nil); return i }

func outInfo() event.Info {
	return event.Info{Chat: w.CustomerPNJID, Sender: w.MeJID, FromMe: true, ID: "O1", TimestampMs: 1000_000}
}

func withChat(c string) event.Info { i := infoOf(); i.Chat, i.Sender = c, c; return i }

func check(t *testing.T, o normalize.Out, x want) {
	t.Helper()
	kind := x.kind
	if kind == "" {
		kind = "message"
	}
	if o.Kind != kind {
		t.Fatalf("kind %q (%s), want %q", o.Kind, o.Reason, kind)
	}
	if x.reason != "" && o.Reason != x.reason {
		t.Errorf("reason %q, want %q", o.Reason, x.reason)
	}
	if x.target != "" && o.TargetID != x.target {
		t.Errorf("target %q", o.TargetID)
	}
	if x.at != 0 && o.At != x.at {
		t.Errorf("at %d, want %d", o.At, x.at)
	}
	if kind == "edit" && x.body != "" && (o.Body == nil || *o.Body != x.body) {
		t.Errorf("edit body %v", o.Body)
	}
	if x.check != nil {
		x.check(t, o)
	}
	if kind != "message" {
		return
	}
	m := o.Message
	if x.typ != "" && m.Type != x.typ {
		t.Errorf("type %q, want %q", m.Type, x.typ)
	}
	if x.body != "" && (m.Body == nil || *m.Body != x.body) {
		t.Errorf("body %v, want %q", deref(m.Body), x.body)
	}
	if x.nullBody && m.Body != nil {
		t.Errorf("body %q, want null", *m.Body)
	}
	if x.quoted != "" && deref(m.Quoted) != x.quoted {
		t.Errorf("quoted %v", deref(m.Quoted))
	}
	if x.emoji != "" && deref(m.ReactionEmoji) != x.emoji {
		t.Errorf("emoji %v", deref(m.ReactionEmoji))
	}
	if x.reactTo != "" && deref(m.ReactionTo) != x.reactTo {
		t.Errorf("reactionTo %v", deref(m.ReactionTo))
	}
	if x.revoked != m.Revoked {
		t.Errorf("revoked %v", m.Revoked)
	}
	if x.chat != nil && m.Chat != *x.chat {
		t.Errorf("chat %+v, want %+v", m.Chat, *x.chat)
	}
	if x.senderJID != "" && deref(m.SenderJID) != x.senderJID {
		t.Errorf("senderJID %v", deref(m.SenderJID))
	}
	if x.senderName != "" && deref(m.SenderName) != x.senderName {
		t.Errorf("senderName %v", deref(m.SenderName))
	}
	if x.senderPN != "" && m.SenderPN != x.senderPN {
		t.Errorf("senderPN %q", m.SenderPN)
	}
	if x.senderLID != "" && m.SenderLID != x.senderLID {
		t.Errorf("senderLID %q", m.SenderLID)
	}
	if x.media != "" && (m.Media == nil || m.Media.Kind != x.media) {
		t.Errorf("media %+v, want %s", m.Media, x.media)
	}
	if x.media == "" && x.typ == "text" && m.Media != nil {
		t.Error("text has media")
	}
	if x.voice != (m.Media != nil && m.Media.VoiceNote) {
		t.Errorf("voice note %v", !x.voice)
	}
}

func deref(p *string) string {
	if p == nil {
		return "<nil>"
	}
	return *p
}

func web(chat string, fromMe bool, id string, ts uint64, m *waE2E.Message) *waWeb.WebMessageInfo {
	return &waWeb.WebMessageInfo{Key: &waCommon.MessageKey{RemoteJID: s(chat), FromMe: proto.Bool(fromMe), ID: s(id)}, MessageTimestamp: proto.Uint64(ts), Message: m}
}

func TestHistorical(t *testing.T) {
	stub := web(w.CustomerPNJID, false, "R1", 1000, nil)
	stub.MessageStubType = waWeb.WebMessageInfo_REVOKE.Enum()
	check(t, normalize.Historical(w.CustomerPNJID, stub, now), want{typ: "text", nullBody: true, revoked: true})

	sys := web(w.Group, false, "S1", 1000, nil)
	sys.MessageStubType = waWeb.WebMessageInfo_GROUP_CHANGE_SUBJECT.Enum()
	sys.MessageStubParameters = []string{"Arisan", "Arisan RT"}
	o := normalize.Historical(w.Group, sys, now)
	check(t, o, want{typ: "system"})
	if want := "stub 21: Arisan, Arisan RT"; deref(o.Message.Body) != want {
		t.Errorf("stub body %q, want %q", deref(o.Message.Body), want)
	}

	g := web(w.Group, false, "G2", 1000, &waE2E.Message{Conversation: s("x")})
	g.Key.Participant = s(w.CustomerLIDJID)
	g.PushName = s("Anggota")
	check(t, normalize.Historical(w.Group, g, now), want{senderJID: w.CustomerLIDJID, senderLID: w.CustomerLID, senderName: "Anggota", at: 0})
	g.Participant = s(w.OtherPNJID)
	check(t, normalize.Historical(w.Group, g, now), want{senderJID: w.OtherPNJID, senderPN: w.OtherPN})

	biz := web(w.CustomerPNJID, false, "B1", 1000, &waE2E.Message{Conversation: s("x")})
	biz.VerifiedBizName = s("Toko")
	o = normalize.Historical(w.CustomerPNJID, biz, now)
	check(t, o, want{senderName: "Toko"})
	if o.Message.SentAt != 1_000_000 {
		t.Errorf("sentAt %d: history timestamps are seconds", o.Message.SentAt)
	}

	check(t, normalize.Historical("status@broadcast", web("status@broadcast", false, "X", 1, &waE2E.Message{Conversation: s("x")}), now), want{kind: "skip", reason: "not a chat: status@broadcast"})
}

func TestMediaSourceIsFlatJSON(t *testing.T) {
	m := w.Image(w.DMPN(false), "x", 1000)
	o := normalize.Live(m.Info, m.Message, now)
	var src normalize.Source
	if err := json.Unmarshal(o.Message.Media.Source, &src); err != nil {
		t.Fatal(err)
	}
	want := normalize.Source{V: 1, Chat: w.CustomerPNJID, Sender: w.CustomerPNJID, ID: m.Info.ID, Kind: "image",
		DirectPath: "/v/t62.7118-24/fake.enc", MediaKey: []byte{1, 2, 3, 4}, FileEncSha256: []byte{5, 6, 7, 8},
		FileSha256: []byte{9, 10, 11, 12}, FileLength: 48213, Mime: "image/jpeg"}
	got, _ := json.Marshal(src)
	exp, _ := json.Marshal(want)
	if string(got) != string(exp) {
		t.Errorf("source %s\nwant %s", got, exp)
	}
	if string(o.Message.Media.Source) != string(exp) {
		t.Errorf("stored source %s", o.Message.Media.Source)
	}
	if !json.Valid(o.Message.Media.Source) || *o.Message.Media.Bytes != 48213 || *o.Message.Media.Width != 1280 {
		t.Error("media facts")
	}
}

func TestUnwrapStopsAfterFive(t *testing.T) {
	inner := &waE2E.Message{Conversation: s("deep")}
	m := inner
	for i := 0; i < 6; i++ {
		m = &waE2E.Message{EphemeralMessage: &waE2E.FutureProofMessage{Message: m}}
	}
	if normalize.Unwrap(m).GetConversation() != "" {
		t.Error("unwrapped more than 5 levels")
	}
	if normalize.Unwrap(m.GetEphemeralMessage().GetMessage()).GetConversation() != "deep" {
		t.Error("5 levels should unwrap")
	}
	if normalize.Unwrap(nil) != nil {
		t.Error("nil")
	}
}
