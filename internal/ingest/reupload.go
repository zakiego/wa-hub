package ingest

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/zakiego/wa-hub/internal/db"
	"github.com/zakiego/wa-hub/internal/jsstr"
)

// Port of src/ingest/reupload.ts.
//
// Fresh copies of history media whose CDN link has expired. WhatsApp keeps a
// file on its CDN for a few weeks; after that the link answers 403, 404 or
// 410 and the media queue parks the item as `expired`. This loop asks the
// account's own phone to upload each one again, the way WhatsApp Web does
// when you tap an old photo: a media retry receipt to the phone, which
// uploads the file and answers with a new path. No message, receipt or
// presence goes to anyone else, and nobody is notified.
//
// It works while the phone is online and still has the file; a file deleted
// from the phone comes back as refused and becomes a placeholder.
//
// Paced with the backfill and the profile photos (one pace for the account).
// Newest first, since a recent file is the most likely still to be on the
// phone. Each item is asked at most MaxReuploads times.

const (
	// How often it looks again while offline or with nothing due.
	ReuploadIdleMs = 10 * Minute
	// A request the phone didn't answer (offline, a timeout) is asked again this much later.
	ReuploadRetryMs = 6 * Hour
	// After WhatsApp says rate-overlimit (429), no requests for this long.
	ReuploadLimitedMs = 6 * Hour
	// How long to wait for the phone's answer before counting the request as unanswered.
	AnswerTimeoutMs int64 = 60_000
)

// ErrPhoneRefused is the phone's "I don't have it": the file is gone from
// the phone, or it can't decrypt it.
var ErrPhoneRefused = errors.New("the phone refused the re-upload")

type ReuploadOptions struct {
	DB    db.DB
	Pacer *Pacer
	// Request is the open socket's re-upload request, or nil while it's down.
	Request func() ReuploadRequest
	// OnQueued tells the media queue a fresh link is waiting.
	OnQueued  func()
	Log       func(string)
	Now       func() int64
	TimeoutMs int64 // 0 means AnswerTimeoutMs
	Sleep     func(ctx context.Context, ms int64, wake <-chan struct{})
}

type Reupload struct {
	o           ReuploadOptions
	pausedUntil atomic.Int64
}

func NewReupload(o ReuploadOptions) *Reupload {
	if o.OnQueued == nil {
		o.OnQueued = func() {}
	}
	if o.Log == nil {
		o.Log = func(m string) { log.Print(m) }
	}
	if o.TimeoutMs == 0 {
		o.TimeoutMs = AnswerTimeoutMs
	}
	if o.Sleep == nil {
		o.Sleep = sleep
	}
	return &Reupload{o: o}
}

func (r *Reupload) logf(format string, a ...any) { r.o.Log(fmt.Sprintf(format, a...)) }

// ask runs the request with the answer timeout, even if the request ignores
// its context.
func (r *Reupload) ask(ctx context.Context, request ReuploadRequest, source []byte) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(r.o.TimeoutMs)*time.Millisecond)
	defer cancel()
	type answer struct {
		fresh []byte
		err   error
	}
	ch := make(chan answer, 1)
	go func() {
		f, err := request(ctx, source)
		ch <- answer{f, err}
	}()
	timeout := func() error {
		secs := strconv.FormatFloat(float64(r.o.TimeoutMs)/1000, 'f', -1, 64)
		return fmt.Errorf("no answer from the phone in %s s", secs)
	}
	select {
	case a := <-ch:
		if a.err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, timeout()
		}
		return a.fresh, a.err
	case <-ctx.Done():
		return nil, timeout()
	}
}

// Step is one request for one item, or the reason there was none: offline,
// limited, idle, paced, queued, gone or unanswered. wait is how long to
// sleep after.
func (r *Reupload) Step(ctx context.Context) (string, int64, error) {
	if r.o.Request() == nil {
		return "offline", ReuploadIdleMs, nil
	}
	start := r.o.Now()
	if p := r.pausedUntil.Load(); p > start {
		return "limited", p - start, nil
	}
	target, err := r.o.DB.Get(ctx,
		`SELECT md.id, md.source, md.reupload_tries FROM media md JOIN messages m ON m.id = md.message_id
       WHERE md.status = 'expired' AND md.reupload_next_at <= ? AND md.source IS NOT NULL
       ORDER BY m.sent_at DESC, md.id DESC LIMIT 1`, start)
	if err != nil {
		return "", 0, err
	}
	if target == nil {
		return "idle", ReuploadIdleMs, nil
	}
	id := db.Int(target, "id")
	tries := db.Int(target, "reupload_tries") + 1

	now := r.o.Now()
	request := r.o.Request()
	if request == nil {
		return "offline", ReuploadIdleMs, nil
	}
	src, perr := ParseSource([]byte(db.Str(target, "source")))
	var fresh []byte
	if perr != nil {
		// Nothing is sent for a source we can't read; it takes the unanswered path.
		err = fmt.Errorf("unreadable source: %w", perr)
	} else {
		// Take checks and claims the slot in one step, so no other loop can take it too.
		if paced := r.o.Pacer.Take(now); paced > 0 {
			return "paced", paced, nil
		}
		fresh, err = r.ask(ctx, request, src.JSON())
	}

	var result string
	if err == nil {
		if _, err := r.o.DB.Run(ctx,
			`UPDATE media SET status = 'pending', source = ?, attempts = 0, next_attempt_at = 0, error = NULL,
           reupload_tries = ? WHERE id = ?`, string(fresh), tries, id); err != nil {
			return "", 0, err
		}
		r.o.OnQueued()
		result = "queued"
	} else {
		status := statusOf(err)
		refused := errors.Is(err, ErrPhoneRefused) || status == 404 || status == 410 || status == 412
		var werr error
		switch {
		case status == 429:
			r.pausedUntil.Store(now + ReuploadLimitedMs)
			r.logf("[reupload] WhatsApp says rate-overlimit; no requests for %d h", ReuploadLimitedMs/Hour)
			_, werr = r.o.DB.Run(ctx, "UPDATE media SET reupload_next_at = ? WHERE id = ?", now+ReuploadLimitedMs, id)
			result = "limited"
		case refused || tries >= MaxReuploads:
			why := fmt.Sprintf("the phone didn't answer %dx", tries)
			if refused {
				why = "the phone no longer has it"
			}
			_, werr = r.o.DB.Run(ctx, "UPDATE media SET status = 'placeholder', source = NULL, error = ?, reupload_tries = ? WHERE id = ?",
				jsstr.Slice(why+": "+err.Error(), 0, 500), tries, id)
			result = "gone"
		default:
			_, werr = r.o.DB.Run(ctx, "UPDATE media SET reupload_tries = ?, reupload_next_at = ?, error = ? WHERE id = ?",
				tries, now+ReuploadRetryMs, jsstr.Slice("re-upload not answered: "+err.Error(), 0, 500), id)
			result = "unanswered"
		}
		if werr != nil {
			return "", 0, werr
		}
		r.logf("[reupload] media %d: %s (%s)", id, result, err)
	}
	after := r.o.Now()
	return result, max(r.o.Pacer.Wait(after), r.pausedUntil.Load()-after, 0), nil
}

// Run steps until ctx ends: a step, the wait it asked for, the next.
func (r *Reupload) Run(ctx context.Context) {
	for ctx.Err() == nil {
		_, wait, err := r.Step(ctx)
		if err != nil {
			r.logf("[reupload] step failed: %s", err)
			wait = ReuploadIdleMs
		}
		if wait <= 0 {
			continue
		}
		r.o.Sleep(ctx, wait, nil)
	}
}
