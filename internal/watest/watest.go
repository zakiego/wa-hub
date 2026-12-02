// Package watest holds test fixtures: synthetic whatsmeow messages and history
// blobs, and a fresh database per test. Ported from test/fixtures.ts and
// test/db.ts. No real numbers or names: every phone number here is in the
// 62800000xxxx test range.
package watest

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"sync/atomic"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"google.golang.org/protobuf/proto"

	"github.com/zakiego/wa-hub/internal/db"
	"github.com/zakiego/wa-hub/internal/event"
)

const (
	Me          = "6280000000001"
	CustomerPN  = "6280000000101"
	CustomerLID = "190000000000101"
	OtherPN     = "6280000000102"
	Group       = "120363000000000001@g.us"

	MeJID          = Me + "@s.whatsapp.net"
	CustomerPNJID  = CustomerPN + "@s.whatsapp.net"
	CustomerLIDJID = CustomerLID + "@lid"
	OtherPNJID     = OtherPN + "@s.whatsapp.net"

	// DefaultPushName is the name a customer's messages carry.
	DefaultPushName = "Pembeli Uji"
)

var counter atomic.Int64

// NextID is a fresh WhatsApp message id.
func NextID() string { return fmt.Sprintf("3EB0%016X", counter.Add(1)) }

// At is seconds since epoch, as WhatsApp gives a message timestamp.
func At(iso string) int64 {
	t, err := time.Parse(time.RFC3339, iso)
	if err != nil {
		panic(err)
	}
	return t.Unix()
}

// Key says who a message is from and where it goes.
type Key struct {
	Chat string // the chat JID
	// Alt is the chat's other address (a phone JID for a LID chat), carried
	// as SenderAlt when the message is not from me and RecipientAlt when it is.
	Alt            string
	FromMe         bool
	Participant    string // the sender in a group
	ParticipantAlt string // the sender's other address in a group
	ID             string // empty means NextID
}

// Msg is one message as whatsmeow hands it over: the info and the protobuf.
type Msg struct {
	Info    event.Info
	Message *waE2E.Message
}

// DMPN is a key on the customer's phone chat.
func DMPN(fromMe bool) Key { return Key{Chat: CustomerPNJID, FromMe: fromMe} }

// DMLID is a key on the customer's LID chat, with the phone as its alternate
// address when alt is set.
func DMLID(fromMe, alt bool) Key {
	k := Key{Chat: CustomerLIDJID, FromMe: fromMe}
	if alt {
		k.Alt = CustomerPNJID
	}
	return k
}

// WithID is k with a fixed id.
func (k Key) WithID(id string) Key {
	k.ID = id
	return k
}

func info(k Key, ts int64, pushName string) event.Info {
	id := k.ID
	if id == "" {
		id = NextID()
	}
	group := len(k.Chat) > 5 && k.Chat[len(k.Chat)-5:] == "@g.us"
	in := event.Info{Chat: k.Chat, FromMe: k.FromMe, Group: group, ID: id, TimestampMs: ts * 1000}
	switch {
	case group:
		in.Sender, in.SenderAlt = k.Participant, k.ParticipantAlt
		if k.FromMe {
			in.Sender = MeJID
		}
	case k.FromMe:
		in.Sender, in.RecipientAlt = MeJID, k.Alt
	default:
		in.Sender, in.SenderAlt = k.Chat, k.Alt
	}
	if !k.FromMe {
		in.PushName = pushName
	}
	return in
}

// Text is a plain text message at ts seconds.
func Text(k Key, body string, ts int64) Msg {
	return TextFrom(k, body, ts, DefaultPushName)
}

// TextFrom is Text with a given push name.
func TextFrom(k Key, body string, ts int64, pushName string) Msg {
	return Msg{Info: info(k, ts, pushName), Message: &waE2E.Message{Conversation: proto.String(body)}}
}

// Image is a photo with an optional caption.
func Image(k Key, caption string, ts int64) Msg {
	img := &waE2E.ImageMessage{
		URL:           proto.String("https://mmg.whatsapp.net/v/t62.7118-24/fake.enc"),
		Mimetype:      proto.String("image/jpeg"),
		FileLength:    proto.Uint64(48213),
		Width:         proto.Uint32(1280),
		Height:        proto.Uint32(960),
		MediaKey:      []byte{1, 2, 3, 4},
		FileEncSHA256: []byte{5, 6, 7, 8},
		FileSHA256:    []byte{9, 10, 11, 12},
		DirectPath:    proto.String("/v/t62.7118-24/fake.enc"),
	}
	if caption != "" {
		img.Caption = proto.String(caption)
	}
	return Msg{Info: info(k, ts, DefaultPushName), Message: &waE2E.Message{ImageMessage: img}}
}

// Video is a 9 second clip.
func Video(k Key, ts int64) Msg {
	return Msg{Info: info(k, ts, DefaultPushName), Message: &waE2E.Message{VideoMessage: &waE2E.VideoMessage{
		URL:           proto.String("https://mmg.whatsapp.net/v/t62.7161-24/fake.enc"),
		Mimetype:      proto.String("video/mp4"),
		Seconds:       proto.Uint32(9),
		FileLength:    proto.Uint64(2_400_000),
		MediaKey:      []byte{1, 2, 3, 4},
		FileEncSHA256: []byte{5, 6, 7, 8},
		FileSHA256:    []byte{9, 10, 11, 12},
		DirectPath:    proto.String("/v/t62.7161-24/fake.enc"),
	}}}
}

// Voice is a 14 second voice note.
func Voice(k Key, ts int64) Msg {
	return Msg{Info: info(k, ts, DefaultPushName), Message: &waE2E.Message{AudioMessage: &waE2E.AudioMessage{
		Mimetype:   proto.String("audio/ogg; codecs=opus"),
		Seconds:    proto.Uint32(14),
		PTT:        proto.Bool(true),
		FileLength: proto.Uint64(22100),
		DirectPath: proto.String("/v/x.enc"),
		MediaKey:   []byte{4, 3, 2, 1},
	}}}
}

// Reaction reacts to targetID with emoji.
func Reaction(k Key, targetID, emoji string, ts int64) Msg {
	return Msg{Info: info(k, ts, ""), Message: &waE2E.Message{ReactionMessage: &waE2E.ReactionMessage{
		Key:               &waCommon.MessageKey{ID: proto.String(targetID)},
		Text:              proto.String(emoji),
		SenderTimestampMS: proto.Int64(ts * 1000),
	}}}
}

// Edit changes targetID's text to body.
func Edit(k Key, targetID, body string, ts int64) Msg {
	return Msg{Info: info(k, ts, ""), Message: &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{
		Key:           &waCommon.MessageKey{ID: proto.String(targetID), RemoteJID: proto.String(k.Chat), FromMe: proto.Bool(k.FromMe)},
		Type:          waE2E.ProtocolMessage_MESSAGE_EDIT.Enum(),
		EditedMessage: &waE2E.Message{Conversation: proto.String(body)},
		TimestampMS:   proto.Int64(ts * 1000),
	}}}
}

// Revoke deletes targetID for everyone.
func Revoke(k Key, targetID string, ts int64) Msg {
	return Msg{Info: info(k, ts, ""), Message: &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{
		Key:  &waCommon.MessageKey{ID: proto.String(targetID), RemoteJID: proto.String(k.Chat), FromMe: proto.Bool(k.FromMe)},
		Type: waE2E.ProtocolMessage_REVOKE.Enum(),
	}}}
}

// Payload is the wm.message payload of m.
func (m Msg) Payload(t testing.TB) []byte {
	t.Helper()
	b, err := event.NewMessage(m.Info, m.Message)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Web is m as history sync hands it over.
func (m Msg) Web() *waWeb.WebMessageInfo {
	w := &waWeb.WebMessageInfo{
		Key: &waCommon.MessageKey{
			RemoteJID: proto.String(m.Info.Chat),
			FromMe:    proto.Bool(m.Info.FromMe),
			ID:        proto.String(m.Info.ID),
		},
		Message:          m.Message,
		MessageTimestamp: proto.Uint64(uint64(m.Info.TimestampMs / 1000)),
	}
	if m.Info.Group && !m.Info.FromMe && m.Info.Sender != "" {
		w.Participant = proto.String(m.Info.Sender)
	}
	if m.Info.PushName != "" {
		w.PushName = proto.String(m.Info.PushName)
	}
	return w
}

// HistoryOpts sets what a blob says besides its messages.
type HistoryOpts struct {
	SyncType *waHistorySync.HistorySync_HistorySyncType // nil means RECENT
	Progress *uint32                                    // nil means 40
	Mappings [][2]string                                // pairs of LID and phone JIDs
	Pushes   [][2]string                                // pairs of JID and push name
	Names    map[string]string                          // conversation JID to its name
}

// History is a blob holding msgs, grouped into conversations, newest first in
// each, as the phone sends it.
func History(msgs []Msg, o HistoryOpts) *waHistorySync.HistorySync {
	st := waHistorySync.HistorySync_RECENT.Enum()
	if o.SyncType != nil {
		st = o.SyncType
	}
	progress := proto.Uint32(40)
	if o.Progress != nil {
		progress = o.Progress
	}
	h := &waHistorySync.HistorySync{SyncType: st, Progress: progress}
	byChat := map[string]*waHistorySync.Conversation{}
	var order []string
	for _, m := range msgs {
		c := byChat[m.Info.Chat]
		if c == nil {
			c = &waHistorySync.Conversation{ID: proto.String(m.Info.Chat)}
			if n, ok := o.Names[m.Info.Chat]; ok {
				c.Name = proto.String(n)
			}
			byChat[m.Info.Chat] = c
			order = append(order, m.Info.Chat)
		}
		c.Messages = append(c.Messages, &waHistorySync.HistorySyncMsg{Message: m.Web()})
	}
	for _, id := range order {
		c := byChat[id]
		sort.SliceStable(c.Messages, func(i, j int) bool {
			return c.Messages[i].GetMessage().GetMessageTimestamp() > c.Messages[j].GetMessage().GetMessageTimestamp()
		})
		h.Conversations = append(h.Conversations, c)
	}
	for _, p := range o.Mappings {
		h.PhoneNumberToLidMappings = append(h.PhoneNumberToLidMappings, &waHistorySync.PhoneNumberToLIDMapping{LidJID: proto.String(p[0]), PnJID: proto.String(p[1])})
	}
	for _, p := range o.Pushes {
		h.Pushnames = append(h.Pushnames, &waHistorySync.Pushname{ID: proto.String(p[0]), Pushname: proto.String(p[1])})
	}
	return h
}

// HistoryPayloads is the wm.history_sync payloads of h.
func HistoryPayloads(t testing.TB, h *waHistorySync.HistorySync) [][]byte {
	t.Helper()
	parts, err := event.NewHistory(h)
	if err != nil {
		t.Fatal(err)
	}
	return parts
}

// TempDir is a fresh folder, removed when the test ends.
func TempDir(t testing.TB) string {
	t.Helper()
	return t.TempDir()
}

// FreshDB is one account's database in a fresh file, closed when the test
// ends. Never :memory:, which would differ from production in locking.
func FreshDB(t testing.TB, account string) db.DB {
	t.Helper()
	if account == "" {
		account = "vorneo"
	}
	d, err := db.Open(context.Background(), db.FileConfig(filepath.Join(t.TempDir(), "inbox.db")), account, account)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}
