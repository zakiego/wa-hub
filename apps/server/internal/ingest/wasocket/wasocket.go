// Package wasocket implements ingest.Socket over whatsmeow. It is the only
// package that imports go.mau.fi/whatsmeow, its store and its sqlstore (the
// guard in internal/guard checks that), and guard_test.go here allows only
// the client methods this file needs. One method here reaches a person:
// SendText, a plain text someone asked for (ADR 0009). The other two sends
// are the history request and the media retry receipt, both to the
// account's own phone.
package wasocket

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waCompanionReg"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waMmsRetry"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
	_ "modernc.org/sqlite" // the "sqlite" driver sqlstore opens

	"github.com/zakiego/wa-hub/internal/event"
	"github.com/zakiego/wa-hub/internal/ingest"
)

// The name the phone shows under Linked devices.
const displayName = "Chrome (Mac OS)"

const pictureTimeout = 30 * time.Second

// KeepAliveDeadMs: keepalives failing this long close the socket so the
// backoff redials. whatsmeow's own reset after the same time only runs with
// its auto reconnect, which is off.
const KeepAliveDeadMs int64 = 3 * 60_000

// Container is the device store: one file per account under DATA_DIR. It
// never goes to Lumbung (ADR 0007).
type Container struct {
	c   *sqlstore.Container
	log *logger
	now func() int64
}

var fingerprint sync.Once

// Open opens (and migrates) DATA_DIR/whatsmeow.db. now is the clock in epoch
// milliseconds.
func Open(ctx context.Context, dataDir, logLevel string, now func() int64) (*Container, error) {
	// The fingerprint goes into the pairing (README rule 3): a desktop Chrome
	// on macOS that asks for the full history on link.
	fingerprint.Do(func() {
		store.DeviceProps.Os = proto.String("Mac OS")
		store.DeviceProps.PlatformType = waCompanionReg.DeviceProps_CHROME.Enum()
		store.DeviceProps.RequireFullSync = proto.Bool(true)
	})
	log := newLogger(logLevel, "")
	dsn := "file:" + filepath.Join(dataDir, "whatsmeow.db") +
		"?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)"
	c, err := sqlstore.New(ctx, "sqlite", dsn, log.Sub("store"))
	if err != nil {
		return nil, fmt.Errorf("whatsmeow device store: %w", err)
	}
	return &Container{c: c, log: log, now: now}, nil
}

func (c *Container) Close() error { return c.c.Close() }

// NewSocket is a client on the first device in the store, or a fresh one.
// It reports through emit; it dials nothing until Connect.
func (c *Container) NewSocket(emit func(ingest.SocketEvent)) (ingest.Socket, error) {
	dev, err := c.c.GetFirstDevice(context.Background())
	if err != nil {
		return nil, err
	}
	return newSocket(whatsmeow.NewClient(dev, c.log.Sub("client")), emit, c.now), nil
}

type socket struct {
	cli  *whatsmeow.Client
	emit func(ingest.SocketEvent)
	now  func() int64
	// ctx is for store lookups inside event handlers; cancelled on Close.
	ctx    context.Context
	cancel context.CancelFunc
	qr     atomic.Bool

	mu      sync.Mutex
	waiters map[string]chan *events.MediaRetry

	// sendRetry replaces the media retry receipt in tests, which can't send.
	sendRetry func(ctx context.Context, info *types.MessageInfo, mediaKey []byte) error
	// sendText replaces the text send in tests, which can't send.
	sendText func(ctx context.Context, to types.JID, m *waE2E.Message) (whatsmeow.SendResponse, error)
}

func newSocket(cli *whatsmeow.Client, emit func(ingest.SocketEvent), now func() int64) *socket {
	// The ingestor's backoff decides when to redial, not whatsmeow.
	cli.EnableAutoReconnect = false
	// The same for the restart WhatsApp asks for right after a pairing (stream
	// error 515): it arrives as events.ManualLoginReconnect and goes through
	// the ingestor's 1 s redial, so a failed reconnect still meets the backoff.
	cli.DisableLoginAutoReconnect = true
	// Asking the phone to resend a message we failed to decrypt would be a
	// request off the shared pace.
	cli.AutomaticMessageRerequestFromPhone = false
	// History blobs are downloaded and handed over as events.HistorySync.
	cli.ManualHistorySyncDownload = false
	// Saved contact names arrive on the first app state sync.
	cli.EmitAppStateEventsOnFullSync = true
	// Never set here: presence, forced active delivery receipts.
	ctx, cancel := context.WithCancel(context.Background())
	s := &socket{cli: cli, emit: emit, now: now, ctx: ctx, cancel: cancel, waiters: map[string]chan *events.MediaRetry{}}
	cli.AddEventHandler(s.handle)
	return s
}

func (s *socket) Paired() bool { return s.cli.Store.ID != nil }

func (s *socket) Connect(ctx context.Context) error { return s.cli.ConnectContext(ctx) }

func (s *socket) Close() {
	s.cancel()
	s.cli.Disconnect()
}

func (s *socket) Me() (string, string) {
	pn := ""
	if s.cli.Store.ID != nil {
		pn = s.cli.Store.ID.String()
	}
	return pn, jidString(s.cli.Store.LID)
}

func (s *socket) PairCode(ctx context.Context, phone string) (string, error) {
	return s.cli.PairPhone(ctx, phone, true, whatsmeow.PairClientChrome, displayName)
}

// ClearDevice deletes the device store's device. One that was never saved
// (the pairing never got as far as an id) is nothing to clear: whatsmeow
// refuses to delete it, and the next socket starts fresh anyway.
func (s *socket) ClearDevice(ctx context.Context) error {
	if s.cli.Store.ID == nil {
		return nil
	}
	return s.cli.Store.Delete(ctx)
}

// RequestHistory asks the phone for count messages before the given one.
// whatsmeow reads the timestamp as seconds despite the field's name.
func (s *socket) RequestHistory(ctx context.Context, chatJID, oldestID string, fromMe bool, oldestSentAt int64, count int) error {
	chat, err := types.ParseJID(chatJID)
	if err != nil {
		return err
	}
	info := &types.MessageInfo{
		MessageSource: types.MessageSource{Chat: chat, IsFromMe: fromMe},
		ID:            oldestID,
		Timestamp:     time.Unix(oldestSentAt/1000, 0),
	}
	_, err = s.cli.SendPeerMessage(ctx, s.cli.BuildHistorySyncRequest(info, count))
	return err
}

// PictureURL is a chat's preview-size photo URL, the size WhatsApp Web loads
// for the chat list. "" means no photo.
func (s *socket) PictureURL(ctx context.Context, jidStr string) (string, error) {
	j, err := types.ParseJID(jidStr)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, pictureTimeout)
	defer cancel()
	info, err := s.cli.GetProfilePictureInfo(ctx, j, &whatsmeow.GetProfilePictureParams{Preview: true})
	if err != nil {
		var iq *whatsmeow.IQError
		switch {
		case errors.Is(err, whatsmeow.ErrProfilePictureUnauthorized):
			return "", &ingest.StatusError{Status: 401, Msg: err.Error()}
		case errors.Is(err, whatsmeow.ErrProfilePictureNotSet):
			return "", &ingest.StatusError{Status: 404, Msg: err.Error()}
		case errors.As(err, &iq):
			return "", &ingest.StatusError{Status: iq.Code, Msg: err.Error()}
		}
		return "", err
	}
	if info == nil {
		return "", nil
	}
	return info.URL, nil
}

func mediaType(kind string) whatsmeow.MediaType {
	switch kind {
	case "video":
		return whatsmeow.MediaVideo
	case "audio":
		return whatsmeow.MediaAudio
	case "document":
		return whatsmeow.MediaDocument
	default: // image, sticker
		return whatsmeow.MediaImage
	}
}

func (s *socket) Download(ctx context.Context, source []byte) ([]byte, error) {
	src, err := ingest.ParseSource(source)
	if err != nil {
		return nil, err
	}
	// A Baileys source may lack the plaintext hash; then it can't be checked.
	allowNoHash := len(src.FileSha256) == 0
	body, err := s.cli.DownloadMediaWithPath(ctx, src.DirectPath, src.FileEncSha256, src.FileSha256, src.MediaKey, mediaType(src.Kind), "", allowNoHash)
	var httpErr whatsmeow.DownloadHTTPError
	if errors.As(err, &httpErr) && httpErr.Response != nil {
		return nil, &ingest.StatusError{Status: httpErr.StatusCode, Msg: err.Error()}
	}
	return body, err
}

func (s *socket) waiter(id string) chan *events.MediaRetry {
	s.mu.Lock()
	defer s.mu.Unlock()
	ch := make(chan *events.MediaRetry, 1)
	s.waiters[id] = ch
	return ch
}

func (s *socket) dropWaiter(id string, ch chan *events.MediaRetry) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.waiters[id] == ch {
		delete(s.waiters, id)
	}
}

func (s *socket) resolve(evt *events.MediaRetry) {
	s.mu.Lock()
	ch := s.waiters[evt.MessageID]
	delete(s.waiters, evt.MessageID)
	s.mu.Unlock()
	if ch != nil {
		ch <- evt
	}
}

// RequestReupload sends the media retry receipt to the account's own phone
// and waits for its answer, which arrives as events.MediaRetry.
func (s *socket) RequestReupload(ctx context.Context, source []byte) ([]byte, error) {
	src, err := ingest.ParseSource(source)
	if err != nil {
		return nil, err
	}
	chat, err := types.ParseJID(src.Chat)
	if err != nil {
		return nil, err
	}
	var sender types.JID
	if src.Sender != "" {
		if sender, err = types.ParseJID(src.Sender); err != nil {
			return nil, err
		}
	}
	info := &types.MessageInfo{
		MessageSource: types.MessageSource{Chat: chat, Sender: sender, IsFromMe: src.FromMe, IsGroup: src.Group},
		ID:            src.ID,
	}
	ch := s.waiter(src.ID)
	defer s.dropWaiter(src.ID, ch)
	send := s.sendRetry
	if send == nil {
		send = s.cli.SendMediaRetryReceipt
	}
	if err := send(ctx, info, src.MediaKey); err != nil {
		return nil, err
	}
	var evt *events.MediaRetry
	select {
	case evt = <-ch:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	notif, err := whatsmeow.DecryptMediaRetryNotification(evt, src.MediaKey)
	if errors.Is(err, whatsmeow.ErrMediaNotAvailableOnPhone) {
		return nil, fmt.Errorf("%w: %s", ingest.ErrPhoneRefused, err)
	}
	if err != nil {
		return nil, err
	}
	switch notif.GetResult() {
	case waMmsRetry.MediaRetryNotification_SUCCESS:
		if notif.GetDirectPath() == "" {
			return nil, errors.New("the phone answered without a new path")
		}
		src.DirectPath = notif.GetDirectPath()
		return src.JSON(), nil
	case waMmsRetry.MediaRetryNotification_NOT_FOUND, waMmsRetry.MediaRetryNotification_DECRYPTION_ERROR:
		return nil, fmt.Errorf("%w (%s)", ingest.ErrPhoneRefused, notif.GetResult())
	default:
		return nil, fmt.Errorf("media retry failed (%s)", notif.GetResult())
	}
}

// SendText sends body to chatJID as a plain text and archives it. whatsmeow
// reports no event for a message this device sent, so the archive event is
// built here from what was sent and the id and time WhatsApp answered with.
// Nothing else goes with it: no presence, no typing, no read receipt.
func (s *socket) SendText(ctx context.Context, chatJID, body string) (string, error) {
	chat, err := types.ParseJID(chatJID)
	if err != nil {
		return "", err
	}
	if chat.Server != types.DefaultUserServer && chat.Server != types.HiddenUserServer && chat.Server != types.GroupServer {
		return "", fmt.Errorf("can't send to %s", chat.Server)
	}
	msg := &waE2E.Message{Conversation: proto.String(body)}
	send := s.sendText
	if send == nil {
		send = func(ctx context.Context, to types.JID, m *waE2E.Message) (whatsmeow.SendResponse, error) {
			return s.cli.SendMessage(ctx, to, m)
		}
	}
	resp, err := send(ctx, chat, msg)
	if errors.Is(err, whatsmeow.ErrMessageTimedOut) {
		return "", fmt.Errorf("%w: %w", ingest.ErrSendUnconfirmed, err)
	}
	if err != nil {
		return "", err
	}
	sender := resp.Sender
	if sender.IsEmpty() && s.cli.Store.ID != nil {
		sender = *s.cli.Store.ID
	}
	at := resp.Timestamp
	if at.IsZero() {
		at = time.UnixMilli(s.now())
	}
	s.mapLID(chat)
	info := types.MessageInfo{
		MessageSource: types.MessageSource{Chat: chat, Sender: sender, IsFromMe: true, IsGroup: chat.Server == types.GroupServer},
		ID:            resp.ID,
		Timestamp:     at,
	}
	b, err := event.NewMessage(infoOf(info), msg)
	if err != nil {
		// Sent, but not archived here: the phone's own copy arrives with the
		// next history sync.
		return resp.ID, nil
	}
	s.emit(ingest.SocketEvent{Type: ingest.EventArchive, Kind: event.KindMessage, Payload: b})
	return resp.ID, nil
}

func jidString(j types.JID) string {
	if j.IsEmpty() {
		return ""
	}
	return j.String()
}
