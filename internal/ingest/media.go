package ingest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"slices"
	"time"

	"github.com/zakiego/wa-hub/internal/db"
	"github.com/zakiego/wa-hub/internal/jsstr"
	"github.com/zakiego/wa-hub/internal/objects"
)

// Port of src/ingest/media.ts.
//
// Media bytes to the object store (Lumbung's bucket), one at a time.
// WhatsApp's CDN links expire, so live media (priority 0) is fetched as soon
// as it lands; history media (priority 1) drips in behind it with a pause
// between items.
//
// A link the CDN no longer serves (403, 404 or 410: it expired) is not
// retried. With re-upload on, the item waits as `expired` until the
// re-upload loop asks the account's own phone for a fresh copy and puts it
// back in this queue. With it off, or once the phone has been asked
// MaxReuploads times, it becomes a placeholder.

// Downloader fetches the bytes a flat media source describes.
type Downloader func(ctx context.Context, source []byte) ([]byte, error)

const (
	MaxAttempts = 6
	// How many times one item may be sent to the phone for a re-upload.
	MaxReuploads          = 3
	HistoryPauseMs  int64 = 1_500
	IdlePollMs      int64 = 30_000
	DefaultMaxBytes int64 = 64 * 1024 * 1024
)

// ExpiredStatuses are the CDN's answers for a link that has expired.
// Retrying the same link can't help.
var ExpiredStatuses = map[int]bool{403: true, 404: true, 410: true}

type MediaOptions struct {
	DB      db.DB
	Objects objects.Store // nil: every item fails and keeps trying
	// Download fails with ErrOffline while the socket is down; the item is
	// then left as it is.
	Download Downloader
	Account  string
	MaxBytes int64 // 0 means DefaultMaxBytes
	// Whether an expired link waits for the re-upload loop (true) or becomes a placeholder.
	Reupload bool
	// Media kinds never downloaded (the account's policy.skip). A row of one
	// that reaches the queue anyway, asked for on demand or queued before the
	// policy changed, becomes a placeholder.
	Skip []string
	Log  func(string)
	Now  func() int64
	// Sleep waits ms or until wake fires or ctx ends. Nil means a timer.
	Sleep func(ctx context.Context, ms int64, wake <-chan struct{})
}

type MediaQueue struct {
	o    MediaOptions
	wake chan struct{}
}

func NewMediaQueue(o MediaOptions) *MediaQueue {
	if o.MaxBytes == 0 {
		o.MaxBytes = DefaultMaxBytes
	}
	if o.Log == nil {
		o.Log = func(m string) { log.Print(m) }
	}
	if o.Sleep == nil {
		o.Sleep = sleep
	}
	return &MediaQueue{o: o, wake: make(chan struct{}, 1)}
}

// sleep waits ms, or until wake fires or ctx ends.
func sleep(ctx context.Context, ms int64, wake <-chan struct{}) {
	t := time.NewTimer(time.Duration(ms) * time.Millisecond)
	defer t.Stop()
	select {
	case <-t.C:
	case <-wake:
	case <-ctx.Done():
	}
}

// Wake tells the queue there is work, without blocking.
func (q *MediaQueue) Wake() {
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

type mediaRow struct {
	id, priority, attempts, reuploadTries, sentAt int64
	kind                                          string
	mime, source                                  *string
	bytes                                         *int64
}

func optStr(r db.Row, k string) *string {
	if v, ok := r[k].(string); ok {
		return &v
	}
	return nil
}

func optInt(r db.Row, k string) *int64 {
	if r[k] == nil {
		return nil
	}
	v := db.Int(r, k)
	return &v
}

func (q *MediaQueue) next(ctx context.Context, now int64) (*mediaRow, error) {
	r, err := q.o.DB.Get(ctx,
		`SELECT md.id, md.kind, md.mime, md.bytes, md.priority, md.attempts, md.reupload_tries, md.source, m.sent_at
       FROM media md JOIN messages m ON m.id = md.message_id
       WHERE md.status = 'pending' AND md.next_attempt_at <= ?
       ORDER BY md.priority, md.id LIMIT 1`, now)
	if err != nil || r == nil {
		return nil, err
	}
	return &mediaRow{
		id: db.Int(r, "id"), priority: db.Int(r, "priority"), attempts: db.Int(r, "attempts"),
		reuploadTries: db.Int(r, "reupload_tries"), sentAt: db.Int(r, "sent_at"), kind: db.Str(r, "kind"),
		mime: optStr(r, "mime"), source: optStr(r, "source"), bytes: optInt(r, "bytes"),
	}, nil
}

// RunOnce processes one item. It returns the item's priority, or nil when
// nothing was due. ErrOffline means the socket is down and the item was left
// as it is.
func (q *MediaQueue) RunOnce(ctx context.Context, now int64) (*int, error) {
	row, err := q.next(ctx, now)
	if err != nil || row == nil {
		return nil, err
	}
	p := int(row.priority)
	if slices.Contains(q.o.Skip, row.kind) {
		return &p, q.placeholder(ctx, row.id, "not kept: the account's media policy skips "+row.kind)
	}
	if q.o.Objects == nil {
		return &p, q.fail(ctx, row, "the object store is not configured", now, true)
	}
	if row.source == nil {
		return &p, q.placeholder(ctx, row.id, "no source message kept")
	}
	if row.bytes != nil && *row.bytes > q.o.MaxBytes {
		return &p, q.placeholder(ctx, row.id, fmt.Sprintf("too big to fetch (%d bytes)", *row.bytes))
	}
	src, err := ParseSource([]byte(*row.source))
	if err != nil {
		// Not dropped: the row keeps its source and retries, so a gap in the
		// parser loses nothing.
		return &p, q.fail(ctx, row, "unreadable source: "+err.Error(), now, false)
	}
	body, err := q.o.Download(ctx, src.JSON())
	if errors.Is(err, ErrOffline) {
		return &p, ErrOffline
	}
	if err != nil {
		if st := statusOf(err); ExpiredStatuses[st] {
			return &p, q.expired(ctx, row, st)
		}
		return &p, q.fail(ctx, row, err.Error(), now, false)
	}
	if int64(len(body)) > q.o.MaxBytes {
		return &p, q.placeholder(ctx, row.id, fmt.Sprintf("too big to keep (%d bytes)", len(body)))
	}
	sum := sha256.Sum256(body)
	sha := hex.EncodeToString(sum[:])
	key := objects.MediaKey(q.o.Account, row.sentAt, sha)
	mime := "application/octet-stream"
	if row.mime != nil {
		mime = *row.mime
	}
	if err := q.o.Objects.Put(ctx, key, body, mime); err != nil {
		return &p, q.fail(ctx, row, err.Error(), now, false)
	}
	_, err = q.o.DB.Run(ctx,
		`UPDATE media SET status = 'stored', object_key = ?, sha256 = ?, bytes = ?, fetched_at = ?, error = NULL,
           attempts = attempts + 1, source = NULL WHERE id = ?`,
		key, sha, len(body), now, row.id)
	return &p, err
}

// expired sends an expired link to the phone for a fresh copy, or makes it a
// placeholder when that's off or used up.
func (q *MediaQueue) expired(ctx context.Context, row *mediaRow, status int) error {
	if !q.o.Reupload || row.reuploadTries >= MaxReuploads {
		asked := ""
		if row.reuploadTries > 0 {
			asked = fmt.Sprintf(", the phone asked %dx", row.reuploadTries)
		}
		return q.placeholder(ctx, row.id, fmt.Sprintf("gone from the WhatsApp CDN (%d%s)", status, asked))
	}
	_, err := q.o.DB.Run(ctx, "UPDATE media SET status = 'expired', error = ?, attempts = attempts + 1 WHERE id = ?",
		fmt.Sprintf("link expired (%d); waiting for the phone to re-upload", status), row.id)
	return err
}

func (q *MediaQueue) placeholder(ctx context.Context, id int64, why string) error {
	_, err := q.o.DB.Run(ctx, "UPDATE media SET status = 'placeholder', error = ?, source = NULL, attempts = attempts + 1 WHERE id = ?", why, id)
	return err
}

func (q *MediaQueue) fail(ctx context.Context, row *mediaRow, why string, now int64, keepTrying bool) error {
	attempts := row.attempts + 1
	final := !keepTrying && attempts >= MaxAttempts
	delay := 6 * Hour
	if attempts < 20 {
		delay = min(6*Hour, Minute<<attempts)
	}
	status := "pending"
	if final {
		status = "failed"
	}
	if _, err := q.o.DB.Run(ctx, "UPDATE media SET status = ?, attempts = ?, next_attempt_at = ?, error = ? WHERE id = ?",
		status, attempts, now+delay, jsstr.Slice(why, 0, 500), row.id); err != nil {
		return err
	}
	if final {
		q.o.Log(fmt.Sprintf("[media] %d failed for good: %s", row.id, why))
	}
	return nil
}

// Run processes the queue until ctx ends. One download at a time, live first.
func (q *MediaQueue) Run(ctx context.Context) {
	for ctx.Err() == nil {
		p, err := q.RunOnce(ctx, q.o.Now())
		wait := IdlePollMs
		switch {
		case errors.Is(err, ErrOffline):
		case err != nil:
			q.o.Log(fmt.Sprintf("[media] queue error: %s", err))
		case p != nil && *p == 0:
			continue
		case p != nil && *p == 1:
			wait = HistoryPauseMs
		}
		q.o.Sleep(ctx, wait, q.wake)
	}
}
