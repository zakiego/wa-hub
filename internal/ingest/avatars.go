package ingest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"math/rand/v2"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/zakiego/wa-hub/internal/objects"
	"github.com/zakiego/wa-hub/internal/store"
)

// Port of src/ingest/avatars.ts.
//
// Profile photos for the inbox's avatars. For each chat (people and groups),
// it asks WhatsApp's server for the photo's URL, the way WhatsApp Web does
// when a chat row scrolls into view, downloads the bytes at once (the URL
// expires), and stores them in the bucket under avatars/. Each chat is asked
// again about weekly.
//
// The lookup is a read-only query (an iq get on w:profile:picture): no
// message, receipt or presence, and nobody is notified. It asks for the
// preview size, which is what WhatsApp Web loads for the chat list.
//
// Paced with the history backfill (one pace for the account). The two take
// turns: while the backfill has a chat due, photos skip a slot only when the
// last slot was theirs, so both fill in side by side instead of photos waiting
// for the whole backfill. The backfill gets the first slot. Slots the backfill
// leaves idle (its chats waiting out a 30 minute retry, or its rest of a few
// hours between requests) go to photos. The
// account's caps (40 an hour, 400 a day) hold for both combined.
//
// A hidden photo (401), a refusal (403) or none at all (404, or no URL) is
// recorded as no photo, so it isn't asked again until the next refresh.

const (
	// Each chat is asked again 6 to 8 days after its last answer, spread so
	// refreshes don't bunch.
	RefreshMinMs = 6 * Day
	RefreshMaxMs = 8 * Day
	// A lookup without an answer (a timeout, a CDN error) is tried again this much later.
	AvatarRetryMs = 12 * Hour
	// How often it looks again while offline, behind the backfill, or with nothing due.
	AvatarIdleMs = 10 * Minute
	// After giving the backfill its turn, look again this much later. By then
	// the backfill has sent or found nothing to send.
	YieldMs int64 = 15_000
	// After WhatsApp says rate-overlimit (429), no lookups for this long.
	LimitedMs             = 6 * Hour
	AvatarMaxBytes  int64 = 1024 * 1024
	fetchTimeout          = 30 * time.Second
	whatsAppWebOrig       = "https://web.whatsapp.com"
)

// WhatsApp's "no photo for you" answers.
var noPhoto = map[int]bool{401: true, 403: true, 404: true}

// PictureFetch downloads a photo URL: the bytes and their content type.
type PictureFetch func(ctx context.Context, url string) ([]byte, string, error)

// AvatarStore is what the photo loop reads and writes. *store.Store implements it.
type AvatarStore interface {
	BackfillDue(ctx context.Context, now int64) (int64, error)
	NextAvatar(ctx context.Context, now int64) (*store.AvatarTarget, error)
	SetAvatar(ctx context.Context, chatID int64, key *string, now, nextAt int64) error
	RetryAvatar(ctx context.Context, chatID int64, nextAt int64) error
}

// BackfillTurn is what photos need from the backfill to hand it a turn.
type BackfillTurn interface {
	Wake()
	// Resting is how long until the backfill may send again; while it
	// rests, photos take its turns.
	Resting(now int64) int64
}

type AvatarOptions struct {
	Store   AvatarStore
	Objects objects.Store
	Account string
	Pacer   *Pacer
	// Request is the open socket's lookup, or nil while it's down.
	Request func() PictureRequest
	Fetch   PictureFetch // nil means FetchPicture over http.DefaultTransport
	// Backfill is the running backfill, or nil when it's off.
	Backfill BackfillTurn
	Random   func() float64
	Log      func(string)
	Now      func() int64
	Sleep    func(ctx context.Context, ms int64, wake <-chan struct{})
}

type Avatars struct {
	o           AvatarOptions
	pausedUntil atomic.Int64
	// The pacer's Taken count right after this loop's last lookup. While it
	// still matches, nobody else has had a slot since, so it's the backfill's
	// turn. Zero matches a fresh pacer, so the backfill goes first.
	lastTurn atomic.Uint64
}

func NewAvatars(o AvatarOptions) *Avatars {
	if o.Random == nil {
		o.Random = rand.Float64
	}
	if o.Log == nil {
		o.Log = func(m string) { log.Print(m) }
	}
	if o.Fetch == nil {
		o.Fetch = func(ctx context.Context, u string) ([]byte, string, error) {
			return FetchPicture(ctx, nil, u, AvatarMaxBytes)
		}
	}
	if o.Sleep == nil {
		o.Sleep = sleep
	}
	return &Avatars{o: o}
}

func (a *Avatars) logf(format string, args ...any) { a.o.Log(fmt.Sprintf(format, args...)) }

// Step is one lookup for one chat, or the reason there was none: offline,
// backfill, limited, idle, paced, stored, none or failed. wait is how long
// to sleep after.
func (a *Avatars) Step(ctx context.Context) (string, int64, error) {
	if a.o.Request() == nil {
		return "offline", AvatarIdleMs, nil
	}
	start := a.o.Now()
	if p := a.pausedUntil.Load(); p > start {
		return "limited", p - start, nil
	}
	// Cheap checks first: while the pace is busy there's nothing to decide.
	if busy := a.o.Pacer.Wait(start); busy > 0 {
		return "paced", busy, nil
	}
	if bf := a.o.Backfill; bf != nil && bf.Resting(start) == 0 && a.o.Pacer.Taken() == a.lastTurn.Load() {
		due, err := a.o.Store.BackfillDue(ctx, start)
		if err != nil {
			return "", 0, err
		}
		if due > 0 {
			// The backfill may be in its idle sleep; wake it so the slot isn't wasted.
			bf.Wake()
			return "backfill", YieldMs, nil
		}
	}
	target, err := a.o.Store.NextAvatar(ctx, start)
	if err != nil {
		return "", 0, err
	}
	if target == nil {
		return "idle", AvatarIdleMs, nil
	}

	now := a.o.Now()
	request := a.o.Request()
	if request == nil {
		return "offline", AvatarIdleMs, nil
	}
	// Take checks and claims the slot in one step, so no other loop can take it too.
	if paced := a.o.Pacer.Take(now); paced > 0 {
		return "paced", paced, nil
	}
	a.lastTurn.Store(a.o.Pacer.Taken())

	result, err := a.lookup(ctx, request, target.ChatID, target.JID, now)
	if err != nil {
		return "", 0, err
	}
	if result != "stored" {
		a.logf("[avatars] chat %d: %s", target.ChatID, result)
	}
	after := a.o.Now()
	return result, max(a.o.Pacer.Wait(after), a.pausedUntil.Load()-after, 0), nil
}

func (a *Avatars) lookup(ctx context.Context, request PictureRequest, chatID int64, jid string, now int64) (string, error) {
	refreshAt := now + RefreshMinMs + int64(math.Floor(a.o.Random()*float64(RefreshMaxMs-RefreshMinMs)))
	u, err := request(ctx, jid)
	if err != nil {
		code := statusOf(err)
		if noPhoto[code] {
			return "none", a.o.Store.SetAvatar(ctx, chatID, nil, now, refreshAt)
		}
		if code == 429 {
			a.pausedUntil.Store(now + LimitedMs)
			a.logf("[avatars] WhatsApp says rate-overlimit; no lookups for %d h", LimitedMs/Hour)
			return "limited", a.o.Store.RetryAvatar(ctx, chatID, now+LimitedMs)
		}
		a.logf("[avatars] lookup for chat %d failed: %s", chatID, err)
		return "failed", a.o.Store.RetryAvatar(ctx, chatID, now+AvatarRetryMs)
	}
	if u == "" {
		return "none", a.o.Store.SetAvatar(ctx, chatID, nil, now, refreshAt)
	}
	body, typ, err := a.o.Fetch(ctx, u)
	if err == nil {
		sum := sha256.Sum256(body)
		key := objects.AvatarKey(a.o.Account, hex.EncodeToString(sum[:]))
		if err = a.o.Objects.Put(ctx, key, body, typ); err == nil {
			return "stored", a.o.Store.SetAvatar(ctx, chatID, &key, a.o.Now(), refreshAt)
		}
	}
	a.logf("[avatars] download for chat %d failed: %s", chatID, err)
	return "failed", a.o.Store.RetryAvatar(ctx, chatID, now+AvatarRetryMs)
}

// Run steps until ctx ends: a step, the wait it asked for, the next.
func (a *Avatars) Run(ctx context.Context) {
	for ctx.Err() == nil {
		_, wait, err := a.Step(ctx)
		if err != nil {
			a.logf("[avatars] step failed: %s", err)
			wait = AvatarIdleMs
		}
		if wait <= 0 {
			continue
		}
		a.o.Sleep(ctx, wait, nil)
	}
}

// FetchPicture downloads a photo from WhatsApp's CDN (pps.whatsapp.net).
// Anything else, a redirect, a non-image, an empty body or more than maxBytes
// is refused. c nil means a client on http.DefaultTransport.
func FetchPicture(ctx context.Context, c *http.Client, rawURL string, maxBytes int64) ([]byte, string, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, "", err
	}
	host := strings.ToLower(u.Hostname())
	if u.Scheme != "https" || !(host == "whatsapp.net" || strings.HasSuffix(host, ".whatsapp.net")) {
		return nil, "", fmt.Errorf("not a WhatsApp photo URL (%s)", u.Hostname())
	}
	client := http.Client{}
	if c != nil {
		client = *c
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return errors.New("redirects are refused") }
	ctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("origin", whatsAppWebOrig)
	res, err := client.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return nil, "", fmt.Errorf("HTTP %d from the CDN", res.StatusCode)
	}
	typ, _, _ := mime.ParseMediaType(res.Header.Get("content-type"))
	typ = strings.ToLower(typ)
	if typ != "image/jpeg" && typ != "image/png" && typ != "image/webp" {
		if typ == "" {
			typ = "no content-type"
		}
		return nil, "", fmt.Errorf("not an image (%s)", typ)
	}
	if n, err := strconv.ParseInt(res.Header.Get("content-length"), 10, 64); err == nil && n > maxBytes {
		return nil, "", errors.New("photo too big")
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, maxBytes+1))
	if err != nil {
		return nil, "", err
	}
	if len(body) == 0 {
		return nil, "", errors.New("empty photo")
	}
	if int64(len(body)) > maxBytes {
		return nil, "", errors.New("photo too big")
	}
	return body, typ, nil
}
