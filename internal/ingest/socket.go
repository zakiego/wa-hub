package ingest

import (
	"context"
	"errors"
	"fmt"
)

// Socket is the seam between the loops and WhatsApp. internal/ingest/wasocket
// implements it over whatsmeow; every test drives a fake. The one thing
// behind it that reaches a person is SendText (ADR 0009). The other requests
// out are history and media re-upload from the account's own phone and
// read-only profile photo lookups.
type Socket interface {
	// Paired reports whether the device store holds a device id.
	Paired() bool
	Connect(ctx context.Context) error
	Close()
	// Me is the account's own phone and LID JIDs, empty while unknown.
	Me() (pn, lid string)
	PairCode(ctx context.Context, phone string) (string, error)
	// ClearDevice drops a half-finished pairing, so the next socket starts fresh.
	ClearDevice(ctx context.Context) error
	// RequestHistory asks the phone for count messages before the given one.
	RequestHistory(ctx context.Context, chatJID, oldestID string, fromMe bool, oldestSentAt int64, count int) error
	// PictureURL is a chat's profile photo URL; "" means no photo.
	PictureURL(ctx context.Context, jid string) (string, error)
	// Download fetches and decrypts the media a media.source describes.
	Download(ctx context.Context, source []byte) ([]byte, error)
	// RequestReupload asks the phone to upload expired media again and waits
	// for its answer; fresh is the source with the new path.
	RequestReupload(ctx context.Context, source []byte) (fresh []byte, err error)
	// SendText sends one plain text to a chat and archives it as the
	// account's own message. id is what WhatsApp calls it.
	SendText(ctx context.Context, chatJID, body string) (id string, err error)
}

// Socket event types.
const (
	EventPairingReady = "pairing_ready" // whatsmeow's first QR on this socket
	EventPairFailed   = "pair_failed"
	EventOpen         = "open"
	EventClosed       = "closed" // Code is WhatsApp's status, 0 when none
	EventArchive      = "archive"
)

// SocketEvent is one thing a socket reports. Archive events carry a wm.*
// Kind and its Payload; OnDemand marks a history chunk that answers a
// backfill request.
type SocketEvent struct {
	Type     string
	Code     int
	Reason   string
	Kind     string
	Payload  []byte
	OnDemand bool

	gen   uint64 // the socket it came from, set by the ingestor
	rawID int64  // its raw_events row, once the ingestor wrote it
}

// StatusError is an HTTP or IQ status from WhatsApp.
type StatusError struct {
	Status int
	Msg    string
}

func (e *StatusError) Error() string {
	if e.Msg == "" {
		return fmt.Sprintf("status %d", e.Status)
	}
	return e.Msg
}

// statusOf is the WhatsApp status an error carries, or 0.
func statusOf(err error) int {
	var se *StatusError
	if errors.As(err, &se) {
		return se.Status
	}
	return 0
}

// The open socket's requests, handed to the loops by the Ingestor's getters.
type (
	HistoryRequest  func(ctx context.Context, chatJID, oldestID string, fromMe bool, oldestSentAt int64, count int) error
	PictureRequest  func(ctx context.Context, jid string) (string, error)
	ReuploadRequest func(ctx context.Context, source []byte) (fresh []byte, err error)
)
