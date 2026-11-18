package watest

import (
	"context"
	"testing"

	"github.com/zakiego/wa-hub/internal/db"
	"github.com/zakiego/wa-hub/internal/event"
)

func TestKeysFillTheAlternateAddressTheWayWhatsmeowDoes(t *testing.T) {
	in := Text(DMLID(false, true), "hi", 100).Info
	if in.Sender != CustomerLIDJID || in.SenderAlt != CustomerPNJID || in.RecipientAlt != "" || in.PushName != DefaultPushName {
		t.Errorf("inbound: %+v", in)
	}
	out := Text(DMLID(true, true), "hi", 100).Info
	if out.Sender != MeJID || out.RecipientAlt != CustomerPNJID || out.SenderAlt != "" || out.PushName != "" {
		t.Errorf("outbound: %+v", out)
	}
	g := Text(Key{Chat: Group, Participant: CustomerLIDJID, ParticipantAlt: CustomerPNJID}, "hi", 100).Info
	if !g.Group || g.Sender != CustomerLIDJID || g.SenderAlt != CustomerPNJID {
		t.Errorf("group: %+v", g)
	}
	if in.TimestampMs != 100_000 {
		t.Errorf("timestamp %d", in.TimestampMs)
	}
	if NextID() == NextID() {
		t.Error("ids repeat")
	}
}

func TestPayloadDecodes(t *testing.T) {
	m := Image(DMPN(false), "Tampak depan", At("2026-11-13T01:00:00Z"))
	info, msg, err := event.DecodeMessage(m.Payload(t))
	if err != nil {
		t.Fatal(err)
	}
	if info != m.Info || msg.GetImageMessage().GetCaption() != "Tampak depan" {
		t.Errorf("got %+v %v", info, msg)
	}
}

func TestHistoryIsNewestFirstPerConversation(t *testing.T) {
	a := Text(DMPN(false), "old", 100)
	b := Text(DMPN(true), "new", 200)
	c := Text(Key{Chat: OtherPNJID}, "other", 150)
	h := History([]Msg{a, b, c}, HistoryOpts{Names: map[string]string{OtherPNJID: "Teman"}})
	if len(h.GetConversations()) != 2 {
		t.Fatalf("got %d conversations", len(h.GetConversations()))
	}
	first := h.GetConversations()[0].GetMessages()
	if first[0].GetMessage().GetKey().GetID() != b.Info.ID || first[1].GetMessage().GetMessageTimestamp() != 100 {
		t.Error("not newest first")
	}
	if h.GetConversations()[1].GetName() != "Teman" || h.GetProgress() != 40 {
		t.Error("names or progress")
	}
	if len(HistoryPayloads(t, h)) != 1 {
		t.Error("expected one part")
	}
}

func TestFreshDBIsMigrated(t *testing.T) {
	d := FreshDB(t, "")
	r, err := d.Get(context.Background(), "SELECT id FROM accounts")
	if err != nil || db.Str(r, "id") != "vorneo" {
		t.Fatalf("got %v, %v", r, err)
	}
}
