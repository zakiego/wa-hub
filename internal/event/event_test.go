package event_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"google.golang.org/protobuf/proto"

	"github.com/zakiego/wa-hub/internal/event"
)

func TestMessageRoundTripKeepsBytesAndBigLengths(t *testing.T) {
	info := event.Info{Chat: "6280000000101@s.whatsapp.net", Sender: "6280000000101@s.whatsapp.net", ID: "3EB0X", TimestampMs: 1_763_000_000_000, PushName: "Pembeli Uji"}
	msg := &waE2E.Message{EphemeralMessage: &waE2E.FutureProofMessage{Message: &waE2E.Message{DocumentMessage: &waE2E.DocumentMessage{
		MediaKey:   []byte{0, 1, 2, 250, 255},
		FileLength: proto.Uint64(1<<32 + 7),
		FileName:   proto.String("brosur.pdf"),
	}}}}
	b, err := event.NewMessage(info, msg)
	if err != nil {
		t.Fatal(err)
	}
	gotInfo, got, err := event.DecodeMessage(b)
	if err != nil {
		t.Fatal(err)
	}
	if gotInfo != info {
		t.Errorf("info: got %+v, want %+v", gotInfo, info)
	}
	if !proto.Equal(got, msg) {
		t.Errorf("message changed in the round trip: %v", got)
	}
	doc := got.GetEphemeralMessage().GetMessage().GetDocumentMessage()
	if !bytes.Equal(doc.GetMediaKey(), []byte{0, 1, 2, 250, 255}) || doc.GetFileLength() != 1<<32+7 {
		t.Errorf("mediaKey %v, fileLength %d", doc.GetMediaKey(), doc.GetFileLength())
	}
	// The stored JSON uses lowerCamel names and is compact.
	if !bytes.Contains(b, []byte(`"timestampMs":1763000000000`)) || !bytes.Contains(b, []byte(`"ephemeralMessage":{`)) {
		t.Errorf("unexpected payload: %s", b)
	}
	// Encoding twice gives the same bytes.
	again, _ := event.NewMessage(info, msg)
	if !bytes.Equal(b, again) {
		t.Error("encoding is not stable")
	}
}

func TestNilMessageRoundTrip(t *testing.T) {
	b, err := event.NewMessage(event.Info{ID: "x"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, m, err := event.DecodeMessage(b)
	if err != nil || m != nil {
		t.Fatalf("got %v, %v", m, err)
	}
}

func TestUnknownFieldsAreDiscarded(t *testing.T) {
	b := []byte(`{"info":{"chat":"a@s.whatsapp.net","id":"x"},"message":{"conversation":"hi","someFutureField":{"a":1}}}`)
	_, m, err := event.DecodeMessage(b)
	if err != nil {
		t.Fatal(err)
	}
	if m.GetConversation() != "hi" {
		t.Errorf("got %v", m)
	}
}

func bigHistory(convs, msgsPer, bodySize int) *waHistorySync.HistorySync {
	h := &waHistorySync.HistorySync{
		SyncType:   waHistorySync.HistorySync_INITIAL_BOOTSTRAP.Enum(),
		Progress:   proto.Uint32(55),
		ChunkOrder: proto.Uint32(3),
		Pushnames:  []*waHistorySync.Pushname{{ID: proto.String("6280000000101@s.whatsapp.net"), Pushname: proto.String("Uji")}},
		PhoneNumberToLidMappings: []*waHistorySync.PhoneNumberToLIDMapping{
			{PnJID: proto.String("6280000000101@s.whatsapp.net"), LidJID: proto.String("190000000000101@lid")},
		},
	}
	body := strings.Repeat("x", bodySize)
	for c := 0; c < convs; c++ {
		chat := fmt.Sprintf("62800000%05d@s.whatsapp.net", c)
		conv := &waHistorySync.Conversation{ID: proto.String(chat), Name: proto.String(fmt.Sprintf("chat %d", c))}
		for i := 0; i < msgsPer; i++ {
			conv.Messages = append(conv.Messages, &waHistorySync.HistorySyncMsg{Message: &waWeb.WebMessageInfo{
				Key:              &waCommon.MessageKey{RemoteJID: proto.String(chat), ID: proto.String(fmt.Sprintf("M%d-%d", c, i))},
				Message:          &waE2E.Message{Conversation: proto.String(body)},
				MessageTimestamp: proto.Uint64(uint64(1_763_000_000 + i)),
			}})
		}
		h.Conversations = append(h.Conversations, conv)
	}
	return h
}

func TestSmallHistoryIsOnePart(t *testing.T) {
	h := bigHistory(2, 3, 10)
	parts, err := event.NewHistory(h)
	if err != nil {
		t.Fatal(err)
	}
	if len(parts) != 1 {
		t.Fatalf("got %d parts", len(parts))
	}
	got, part, n, err := event.DecodeHistory(parts[0])
	if err != nil || part != 1 || n != 1 || !proto.Equal(got, h) {
		t.Fatalf("part %d of %d, err %v", part, n, err)
	}
}

func TestBigHistorySplitsUnderTheLimit(t *testing.T) {
	// About 9 MiB: 30 conversations of 30 messages of 10 KB.
	h := bigHistory(30, 32, 10_000)
	whole, _ := event.Encode(h)
	if len(whole) < 9<<20 {
		t.Fatalf("fixture is only %d bytes", len(whole))
	}
	parts, err := event.NewHistory(h)
	if err != nil {
		t.Fatal(err)
	}
	if len(parts) < 3 {
		t.Fatalf("got %d parts", len(parts))
	}
	var convs []*waHistorySync.Conversation
	for i, p := range parts {
		if len(p) > event.MaxPart {
			t.Errorf("part %d is %d bytes", i+1, len(p))
		}
		got, part, n, err := event.DecodeHistory(p)
		if err != nil {
			t.Fatal(err)
		}
		if part != i+1 || n != len(parts) {
			t.Errorf("part %d says %d of %d", i+1, part, n)
		}
		if got.GetSyncType() != h.GetSyncType() || got.GetProgress() != 55 || got.GetChunkOrder() != 3 {
			t.Errorf("part %d lost its sync fields", i+1)
		}
		first := i == 0
		if (len(got.GetPushnames()) > 0) != first || (len(got.GetPhoneNumberToLidMappings()) > 0) != first {
			t.Errorf("part %d: push names and mappings belong on part 1 only", i+1)
		}
		convs = append(convs, got.GetConversations()...)
	}
	if !proto.Equal(&waHistorySync.HistorySync{Conversations: convs}, &waHistorySync.HistorySync{Conversations: h.Conversations}) {
		t.Error("the parts don't decode back to the same conversations")
	}
}

func TestOneHugeConversationSplitsByMessages(t *testing.T) {
	h := bigHistory(1, 40, 10_000)
	parts, err := event.SplitHistory(h, 100_000)
	if err != nil {
		t.Fatal(err)
	}
	if len(parts) < 4 {
		t.Fatalf("got %d parts", len(parts))
	}
	var ids []string
	for _, p := range parts {
		if len(p) > 100_000 {
			t.Errorf("part is %d bytes", len(p))
		}
		got, _, _, err := event.DecodeHistory(p)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range got.GetConversations() {
			if c.GetName() != "chat 0" {
				t.Error("a piece lost its conversation's name")
			}
			for _, m := range c.GetMessages() {
				ids = append(ids, m.GetMessage().GetKey().GetID())
			}
		}
	}
	if len(ids) != 40 || ids[0] != "M0-0" || ids[39] != "M0-39" {
		t.Errorf("got %d messages: %v", len(ids), ids)
	}
}

func TestPlainPayloadsUseLowerCamel(t *testing.T) {
	b, _ := event.Encode(event.Contact{JID: "a@lid", PN: "62@s.whatsapp.net", FullName: "Pak Uji"})
	if string(b) != `{"jid":"a@lid","pn":"62@s.whatsapp.net","fullName":"Pak Uji"}` {
		t.Errorf("got %s", b)
	}
	var m event.LIDMapping
	if err := json.Unmarshal([]byte(`{"lid":"1@lid","pn":"62"}`), &m); err != nil || m.LID != "1@lid" {
		t.Errorf("got %+v, %v", m, err)
	}
	if !event.IsHandled(event.KindGroup) || event.IsHandled("messages.upsert") {
		t.Error("IsHandled")
	}
}

// A part is measured as it is stored: json.Marshal turns each <, > and & into
// six bytes, so text full of links must still pack parts under the limit.
func TestEscapedTextStillSplitsUnderTheLimit(t *testing.T) {
	h := bigHistory(12, 10, 0)
	body := strings.Repeat("https://a.b/?x=1&y=<2>", 200)
	for _, c := range h.Conversations {
		for _, m := range c.Messages {
			m.Message.Message = &waE2E.Message{Conversation: proto.String(body)}
		}
	}
	parts, err := event.SplitHistory(h, 100_000)
	if err != nil {
		t.Fatal(err)
	}
	if len(parts) < 4 {
		t.Fatalf("got %d parts", len(parts))
	}
	for i, p := range parts {
		if len(p) > 100_000 {
			t.Errorf("part %d is %d bytes", i+1, len(p))
		}
	}
}
