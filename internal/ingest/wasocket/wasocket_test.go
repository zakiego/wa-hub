package wasocket

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/proto/waMmsRetry"
	"go.mau.fi/whatsmeow/proto/waSyncAction"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"go.mau.fi/whatsmeow/util/gcmutil"
	"go.mau.fi/whatsmeow/util/hkdfutil"
	"google.golang.org/protobuf/proto"

	"github.com/zakiego/wa-hub/internal/event"
	"github.com/zakiego/wa-hub/internal/ingest"
	"github.com/zakiego/wa-hub/internal/normalize"
)

// Every test here builds a client over a fresh device store in a temp dir
// and never connects it: nothing dials WhatsApp.

type sink struct {
	mu  sync.Mutex
	evs []ingest.SocketEvent
}

func (k *sink) emit(ev ingest.SocketEvent) { k.mu.Lock(); k.evs = append(k.evs, ev); k.mu.Unlock() }

func (k *sink) take() []ingest.SocketEvent {
	k.mu.Lock()
	defer k.mu.Unlock()
	out := k.evs
	k.evs = nil
	return out
}

func newTestSocket(t *testing.T) (*socket, *sink) {
	t.Helper()
	c, err := Open(context.Background(), t.TempDir(), "error", testNow)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	k := &sink{}
	s, err := c.NewSocket(k.emit)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s.(*socket), k
}

// testClock is what testNow returns, epoch ms.
var testClock = time.Date(2026, 11, 13, 2, 0, 0, 0, time.UTC).UnixMilli()

func testNow() int64 { return testClock }

func jid(t *testing.T, s string) types.JID {
	t.Helper()
	j, err := types.ParseJID(s)
	if err != nil {
		t.Fatal(err)
	}
	return j
}

func TestFreshSocketSettings(t *testing.T) {
	s, _ := newTestSocket(t)
	if s.Paired() {
		t.Error("a fresh device reads as paired")
	}
	if s.cli.EnableAutoReconnect || !s.cli.DisableLoginAutoReconnect || s.cli.AutomaticMessageRerequestFromPhone || s.cli.ManualHistorySyncDownload || !s.cli.EmitAppStateEventsOnFullSync {
		t.Error("client settings")
	}
	if s.cli.IsConnected() {
		t.Error("connected without Connect")
	}
}

func TestLifecycleTranslation(t *testing.T) {
	s, k := newTestSocket(t)
	cases := []struct {
		evt  any
		want ingest.SocketEvent
	}{
		{&events.QR{Codes: []string{"a"}}, ingest.SocketEvent{Type: ingest.EventPairingReady}},
		{&events.QR{Codes: []string{"b"}}, ingest.SocketEvent{}}, // only the first QR per socket
		{&events.PairError{Error: errors.New("bad")}, ingest.SocketEvent{Type: ingest.EventPairFailed, Reason: "bad"}},
		{&events.Connected{}, ingest.SocketEvent{Type: ingest.EventOpen}},
		{&events.LoggedOut{OnConnect: false}, ingest.SocketEvent{Type: ingest.EventClosed, Code: 401}},
		{&events.LoggedOut{OnConnect: true, Reason: events.ConnectFailureLoggedOut}, ingest.SocketEvent{Type: ingest.EventClosed, Code: 401}},
		{&events.LoggedOut{OnConnect: true, Reason: events.ConnectFailureMainDeviceGone}, ingest.SocketEvent{Type: ingest.EventClosed, Code: 403}},
		{&events.StreamReplaced{}, ingest.SocketEvent{Type: ingest.EventClosed, Code: 440}},
		{&events.TemporaryBan{Code: events.TempBanSentToTooManyPeople, Expire: time.Hour}, ingest.SocketEvent{Type: ingest.EventClosed, Code: 463}},
		{&events.ConnectFailure{Reason: events.ConnectFailureServiceUnavailable, Message: "busy"}, ingest.SocketEvent{Type: ingest.EventClosed, Code: 503, Reason: "busy"}},
		{&events.ClientOutdated{}, ingest.SocketEvent{Type: ingest.EventClosed, Code: 405}},
		{&events.Disconnected{}, ingest.SocketEvent{Type: ingest.EventClosed, Code: 0}},
		{&events.StreamError{Code: "500"}, ingest.SocketEvent{Type: ingest.EventClosed, Code: 0}},
		{&events.ManualLoginReconnect{}, ingest.SocketEvent{Type: ingest.EventClosed, Code: 515}},
		{&events.Receipt{}, ingest.SocketEvent{}},
		{&events.Presence{}, ingest.SocketEvent{}},
		{&events.CallOffer{}, ingest.SocketEvent{}},
	}
	for _, c := range cases {
		s.handle(c.evt)
		got := k.take()
		if c.want.Type == "" {
			if len(got) != 0 {
				t.Errorf("%T emitted %v", c.evt, got)
			}
			continue
		}
		if len(got) != 1 || got[0].Type != c.want.Type || got[0].Code != c.want.Code ||
			(c.want.Reason != "" && got[0].Reason != c.want.Reason) {
			t.Errorf("%T: got %+v, want %+v", c.evt, got, c.want)
		}
	}
}

// New: whatsmeow only resets a silent connection itself when its own
// reconnect is on, which it isn't here. A keepalive that has failed for over
// 3 minutes closes the socket, so the backoff redials; a shorter outage
// doesn't.
func TestKeepAliveTimeoutClosesAfterThreeMinutes(t *testing.T) {
	s, k := newTestSocket(t)
	now := time.UnixMilli(testClock)
	s.handle(&events.KeepAliveTimeout{ErrorCount: 2, LastSuccess: now.Add(-time.Minute)})
	if got := k.take(); len(got) != 0 {
		t.Fatalf("closed after a minute: %v", got)
	}
	s.handle(&events.KeepAliveTimeout{ErrorCount: 7, LastSuccess: now.Add(-3*time.Minute - time.Second)})
	got := k.take()
	if len(got) != 1 || got[0].Type != ingest.EventClosed || got[0].Code != 0 || got[0].Reason != "keepalive timeout" {
		t.Fatalf("got %+v", got)
	}
}

// New: a pairing that never completed left no device in the store, and
// whatsmeow refuses to delete one without an id. That's nothing to clear,
// not an error to log on every failed attempt.
func TestClearDeviceOnAnUnsavedDevice(t *testing.T) {
	s, _ := newTestSocket(t)
	if err := s.ClearDevice(context.Background()); err != nil {
		t.Fatalf("ClearDevice on a fresh device: %v", err)
	}
}

func TestMessageTranslation(t *testing.T) {
	s, k := newTestSocket(t)
	ts := time.Date(2026, 11, 13, 1, 0, 0, 0, time.UTC)
	img := &waE2E.Message{EphemeralMessage: &waE2E.FutureProofMessage{Message: &waE2E.Message{ImageMessage: &waE2E.ImageMessage{
		DirectPath: proto.String("/v/x.enc"), MediaKey: []byte{1, 2}, Mimetype: proto.String("image/jpeg"), FileLength: proto.Uint64(1 << 33),
	}}}}
	s.handle(&events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{Chat: jid(t, "6280000000101@s.whatsapp.net"), Sender: jid(t, "6280000000101@s.whatsapp.net"), SenderAlt: jid(t, "190000000000101@lid")},
			ID:            "3EB0A", PushName: "Pembeli Uji", Timestamp: ts,
		},
		Message:    img.GetEphemeralMessage().GetMessage(),
		RawMessage: img,
	})
	got := k.take()
	if len(got) != 1 || got[0].Kind != event.KindMessage {
		t.Fatalf("got %+v", got)
	}
	info, m, err := event.DecodeMessage(got[0].Payload)
	if err != nil {
		t.Fatal(err)
	}
	if info.Chat != "6280000000101@s.whatsapp.net" || info.SenderAlt != "190000000000101@lid" || info.ID != "3EB0A" || info.TimestampMs != ts.UnixMilli() || info.PushName != "Pembeli Uji" || info.RecipientAlt != "" {
		t.Errorf("info %+v", info)
	}
	// The raw message, still wrapped, with its bytes and a length past 2^32.
	if m.GetEphemeralMessage().GetMessage().GetImageMessage().GetFileLength() != 1<<33 {
		t.Errorf("message %v", m)
	}
	out := normalize.Live(info, m, ts.UnixMilli())
	if out.Message == nil || out.Message.Media == nil || out.Message.Media.Kind != "image" {
		t.Errorf("normalized %+v", out)
	}
}

func TestHistoryTranslation(t *testing.T) {
	s, k := newTestSocket(t)
	conv := &waHistorySync.Conversation{ID: proto.String("6280000000101@s.whatsapp.net")}
	s.handle(&events.HistorySync{Data: &waHistorySync.HistorySync{SyncType: waHistorySync.HistorySync_RECENT.Enum(), Conversations: []*waHistorySync.Conversation{conv}}})
	s.handle(&events.HistorySync{Data: &waHistorySync.HistorySync{SyncType: waHistorySync.HistorySync_ON_DEMAND.Enum(), Conversations: []*waHistorySync.Conversation{conv}}})
	got := k.take()
	if len(got) != 2 || got[0].Kind != event.KindHistory || got[0].OnDemand || !got[1].OnDemand {
		t.Fatalf("got %+v", got)
	}
	h, part, parts, err := event.DecodeHistory(got[1].Payload)
	if err != nil || part != 1 || parts != 1 || len(h.GetConversations()) != 1 {
		t.Errorf("decoded %v %d/%d %v", h, part, parts, err)
	}
}

func TestNameAndGroupTranslation(t *testing.T) {
	s, k := newTestSocket(t)
	s.handle(&events.Contact{JID: jid(t, "6280000000101@s.whatsapp.net"), Action: &waSyncAction.ContactAction{
		FullName: proto.String("Pak Budi"), FirstName: proto.String("Budi"), LidJID: proto.String("190000000000101@lid"),
	}})
	s.handle(&events.Contact{JID: jid(t, "6280000000102@s.whatsapp.net")}) // removed: dropped
	s.handle(&events.PushName{JID: jid(t, "190000000000101@lid"), JIDAlt: jid(t, "6280000000101@s.whatsapp.net"), NewPushName: "Budi"})
	s.handle(&events.BusinessName{JID: jid(t, "6280000000103@s.whatsapp.net"), NewBusinessName: "Toko"})
	s.handle(&events.GroupInfo{JID: jid(t, "120363000000000001@g.us"), Name: &types.GroupName{Name: "Rapat"}})
	s.handle(&events.GroupInfo{JID: jid(t, "120363000000000001@g.us")}) // no name change: dropped
	joined := &events.JoinedGroup{}
	joined.JID = jid(t, "120363000000000002@g.us")
	joined.Name = "Baru"
	s.handle(joined)
	got := k.take()
	want := []struct{ kind, payload string }{
		{event.KindContact, `{"jid":"6280000000101@s.whatsapp.net","lid":"190000000000101@lid","fullName":"Pak Budi","firstName":"Budi"}`},
		{event.KindPushName, `{"jid":"190000000000101@lid","jidAlt":"6280000000101@s.whatsapp.net","name":"Budi"}`},
		{event.KindBizName, `{"jid":"6280000000103@s.whatsapp.net","name":"Toko"}`},
		{event.KindGroup, `{"jid":"120363000000000001@g.us","subject":"Rapat"}`},
		{event.KindGroup, `{"jid":"120363000000000002@g.us","subject":"Baru"}`},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d events: %+v", len(got), got)
	}
	for i, w := range want {
		if got[i].Kind != w.kind || string(got[i].Payload) != w.payload {
			t.Errorf("%d: %s %s, want %s %s", i, got[i].Kind, got[i].Payload, w.kind, w.payload)
		}
	}
}

func TestLIDLookupEmitsTheMappingFirst(t *testing.T) {
	c, err := Open(context.Background(), t.TempDir(), "error", testNow)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	k := &sink{}
	sock, err := c.NewSocket(k.emit)
	if err != nil {
		t.Fatal(err)
	}
	s := sock.(*socket)
	// A fresh device gets its LID map once saved; a paired one always has it.
	s.cli.Store.LIDs = c.c.LIDMap
	ctx := context.Background()
	lid, pn := jid(t, "190000000000101@lid"), jid(t, "6280000000101@s.whatsapp.net")
	if err := s.cli.Store.LIDs.PutLIDMapping(ctx, lid, pn); err != nil {
		t.Fatal(err)
	}
	msg := &events.Message{
		Info:       types.MessageInfo{MessageSource: types.MessageSource{Chat: lid, Sender: lid}, ID: "X", Timestamp: time.Unix(1763000000, 0)},
		RawMessage: &waE2E.Message{Conversation: proto.String("halo")},
	}
	s.handle(msg)
	got := k.take()
	if len(got) != 2 || got[0].Kind != event.KindLIDMapping || got[1].Kind != event.KindMessage {
		t.Fatalf("got %+v", got)
	}
	if string(got[0].Payload) != `{"lid":"190000000000101@lid","pn":"6280000000101@s.whatsapp.net"}` {
		t.Errorf("mapping %s", got[0].Payload)
	}
	// With the alternate address on the message, no lookup is needed.
	msg.Info.SenderAlt = pn
	s.handle(msg)
	if got := k.take(); len(got) != 1 || got[0].Kind != event.KindMessage {
		t.Errorf("with an alternate address: %+v", got)
	}
}

func source() ingest.Source {
	return ingest.Source{V: 1, Chat: "6280000000101@s.whatsapp.net", Sender: "6280000000101@s.whatsapp.net", ID: "3EB0R", Kind: "image",
		DirectPath: "/v/old.enc", MediaKey: []byte("0123456789abcdef0123456789abcdef"), Mime: "image/jpeg"}
}

// encryptedRetry is the phone's answer as whatsmeow parses it, encrypted the
// way mediaretry.go decrypts it.
func encryptedRetry(t *testing.T, src ingest.Source, notif *waMmsRetry.MediaRetryNotification) *events.MediaRetry {
	t.Helper()
	plain, err := proto.Marshal(notif)
	if err != nil {
		t.Fatal(err)
	}
	key := hkdfutil.SHA256(src.MediaKey, nil, []byte("WhatsApp Media Retry Notification"), 32)
	iv := []byte("123456789012")
	ct, err := gcmutil.Encrypt(key, iv, plain, []byte(src.ID))
	if err != nil {
		t.Fatal(err)
	}
	return &events.MediaRetry{Ciphertext: ct, IV: iv, MessageID: src.ID}
}

func TestRequestReuploadResolvesOnTheMatchingRetry(t *testing.T) {
	s, _ := newTestSocket(t)
	src := source()
	var sent *types.MessageInfo
	sentCh := make(chan struct{})
	s.sendRetry = func(_ context.Context, info *types.MessageInfo, key []byte) error {
		sent = info
		close(sentCh)
		return nil
	}
	done := make(chan struct{})
	var fresh []byte
	var err error
	go func() {
		fresh, err = s.RequestReupload(context.Background(), src.JSON())
		close(done)
	}()
	<-sentCh
	s.handle(&events.MediaRetry{MessageID: "someone else", Error: &events.MediaRetryError{Code: 2}}) // not ours
	s.handle(encryptedRetry(t, src, &waMmsRetry.MediaRetryNotification{
		StanzaID: proto.String(src.ID), DirectPath: proto.String("/v/fresh.enc"), Result: waMmsRetry.MediaRetryNotification_SUCCESS.Enum(),
	}))
	<-done
	if err != nil {
		t.Fatal(err)
	}
	got, perr := ingest.ParseSource(fresh)
	if perr != nil || got.DirectPath != "/v/fresh.enc" || got.ID != src.ID {
		t.Errorf("fresh %s %v", fresh, perr)
	}
	if sent.ID != src.ID || sent.Chat.String() != src.Chat || sent.IsFromMe {
		t.Errorf("sent %+v", sent)
	}
}

func TestRequestReuploadRefusedAndTimeout(t *testing.T) {
	s, _ := newTestSocket(t)
	src := source()
	s.sendRetry = func(context.Context, *types.MessageInfo, []byte) error {
		go s.handle(&events.MediaRetry{MessageID: src.ID, Error: &events.MediaRetryError{Code: 2}})
		return nil
	}
	if _, err := s.RequestReupload(context.Background(), src.JSON()); !errors.Is(err, ingest.ErrPhoneRefused) {
		t.Errorf("not on the phone: %v", err)
	}
	s.sendRetry = func(context.Context, *types.MessageInfo, []byte) error {
		go s.handle(encryptedRetry(t, src, &waMmsRetry.MediaRetryNotification{StanzaID: proto.String(src.ID), Result: waMmsRetry.MediaRetryNotification_NOT_FOUND.Enum()}))
		return nil
	}
	if _, err := s.RequestReupload(context.Background(), src.JSON()); !errors.Is(err, ingest.ErrPhoneRefused) {
		t.Errorf("NOT_FOUND: %v", err)
	}
	s.sendRetry = func(context.Context, *types.MessageInfo, []byte) error { return nil }
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if _, err := s.RequestReupload(ctx, src.JSON()); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("no answer: %v", err)
	}
	if len(s.waiters) != 0 {
		t.Errorf("%d waiters left", len(s.waiters))
	}
}

func TestLoggerLevelsAndCut(t *testing.T) {
	l := newLogger("bogus", "")
	if l.min != levels["warn"] {
		t.Errorf("default level %d", l.min)
	}
	sub := l.Sub("client").(*logger).Sub("socket").(*logger)
	if sub.module != "client/socket" || !strings.Contains(sub.module, "/") {
		t.Errorf("module %q", sub.module)
	}
}

// New (ADR 0009): a sent text is archived as the account's own message, with
// the id and time WhatsApp answered, since whatsmeow reports no event for it.
func TestSendTextArchivesWhatItSent(t *testing.T) {
	s, k := newTestSocket(t)
	var to types.JID
	var body string
	s.sendText = func(_ context.Context, j types.JID, m *waE2E.Message) (whatsmeow.SendResponse, error) {
		to, body = j, m.GetConversation()
		return whatsmeow.SendResponse{ID: "3EB0SENT", Timestamp: time.UnixMilli(testClock + 2_000), Sender: jid(t, "6280000000001:7@s.whatsapp.net")}, nil
	}
	id, err := s.SendText(context.Background(), "6280000000555@s.whatsapp.net", "Siap, kak")
	if err != nil || id != "3EB0SENT" {
		t.Fatalf("%q %v", id, err)
	}
	if to.String() != "6280000000555@s.whatsapp.net" || body != "Siap, kak" {
		t.Fatalf("sent %q to %s", body, to)
	}
	evs := k.take()
	if len(evs) != 1 || evs[0].Type != ingest.EventArchive || evs[0].Kind != event.KindMessage {
		t.Fatalf("events %+v", evs)
	}
	info, msg, err := event.DecodeMessage(evs[0].Payload)
	if err != nil {
		t.Fatal(err)
	}
	m := normalize.Live(info, msg, testClock).Message
	if m == nil {
		t.Fatal("the archived event is no message")
	}
	if !m.FromMe || m.WaMessageID != "3EB0SENT" || m.Type != "text" || m.SentAt != testClock+2_000 {
		t.Fatalf("archived %+v", m)
	}
}

func TestSendTextRefusesWhatIsNotAChat(t *testing.T) {
	s, k := newTestSocket(t)
	s.sendText = func(context.Context, types.JID, *waE2E.Message) (whatsmeow.SendResponse, error) {
		t.Fatal("asked WhatsApp")
		return whatsmeow.SendResponse{}, nil
	}
	for _, to := range []string{"status@broadcast", "120363000000000000@newsletter", "not a jid@@"} {
		if _, err := s.SendText(context.Background(), to, "x"); err == nil {
			t.Errorf("%s: sent", to)
		}
	}
	if evs := k.take(); len(evs) != 0 {
		t.Fatalf("archived %+v", evs)
	}
}

func TestAFailedSendArchivesNothing(t *testing.T) {
	s, k := newTestSocket(t)
	s.sendText = func(context.Context, types.JID, *waE2E.Message) (whatsmeow.SendResponse, error) {
		return whatsmeow.SendResponse{}, errors.New("not connected")
	}
	if _, err := s.SendText(context.Background(), "6280000000555@s.whatsapp.net", "x"); err == nil {
		t.Fatal("no error")
	}
	if evs := k.take(); len(evs) != 0 {
		t.Fatalf("archived %+v", evs)
	}
}
