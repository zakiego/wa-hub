package ingest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/zakiego/wa-hub/internal/db"
	"github.com/zakiego/wa-hub/internal/event"
	"github.com/zakiego/wa-hub/internal/store"
	w "github.com/zakiego/wa-hub/internal/watest"
)

type fakeTurn struct {
	wakes   atomic.Int64
	resting atomic.Int64
}

func (f *fakeTurn) Wake()               { f.wakes.Add(1) }
func (f *fakeTurn) Resting(int64) int64 { return f.resting.Load() }

type avatarHarness struct {
	t        *testing.T
	db       db.DB
	store    *store.Store
	av       *Avatars
	pacer    *Pacer
	backfill *fakeTurn
	objects  *fakeObjects
	asked    []string
	clock    int64
}

func newAvatarHarness(t *testing.T, answer func(jid string) (string, error), online bool) *avatarHarness {
	t.Helper()
	d := w.FreshDB(t, "vorneo")
	h := &avatarHarness{t: t, db: d, store: store.New(d, true, "all"), pacer: pace(nil), backfill: &fakeTurn{}, objects: &fakeObjects{}, clock: morning}
	if answer == nil {
		answer = func(string) (string, error) { return "https://pps.whatsapp.net/v/t61/photo.jpg?oh=1&oe=2", nil }
	}
	request := func(_ context.Context, jid string) (string, error) {
		h.asked = append(h.asked, jid)
		return answer(jid)
	}
	h.av = NewAvatars(AvatarOptions{
		Store: h.store, Objects: h.objects, Account: "vorneo", Pacer: h.pacer, Backfill: h.backfill,
		Request: func() PictureRequest {
			if !online {
				return nil
			}
			return request
		},
		Fetch:  func(context.Context, string) ([]byte, string, error) { return jpeg, "image/jpeg", nil },
		Log:    func(string) {},
		Now:    func() int64 { return h.clock },
		Random: func() float64 { return 0.5 },
	})
	return h
}

func (h *avatarHarness) live(msgs ...w.Msg) {
	h.t.Helper()
	for _, m := range msgs {
		if _, err := h.store.Ingest(bg, event.KindMessage, m.Payload(h.t), h.clock); err != nil {
			h.t.Fatal(err)
		}
	}
}

// many adds n chats in one history blob, each with one message.
func (h *avatarHarness) many(n int, prefix string) {
	h.t.Helper()
	msgs := make([]w.Msg, n)
	for i := range n {
		msgs[i] = w.Text(w.Key{Chat: fmt.Sprintf("%s%07d@s.whatsapp.net", prefix, i)}, "halo", w.At("2026-11-16T02:00:00Z")+int64(i))
	}
	for _, p := range w.HistoryPayloads(h.t, w.History(msgs, w.HistoryOpts{})) {
		if _, err := h.store.Ingest(bg, event.KindHistory, p, h.clock); err != nil {
			h.t.Fatal(err)
		}
	}
}

func (h *avatarHarness) exec(q string, args ...any) {
	h.t.Helper()
	if _, err := h.db.Run(bg, q, args...); err != nil {
		h.t.Fatal(err)
	}
}

func (h *avatarHarness) finishBackfill() { h.exec("UPDATE chats SET backfill = 'done'") }

// backfillRetryIn makes every pending backfill chat wait out a retry until ms from now.
func (h *avatarHarness) backfillRetryIn(ms int64) {
	h.exec("UPDATE chats SET backfill_at = ? WHERE backfill = 'pending'", h.clock+ms)
}

func (h *avatarHarness) step() (string, int64) {
	h.t.Helper()
	r, wait, err := h.av.Step(bg)
	if err != nil {
		h.t.Fatal(err)
	}
	return r, wait
}

func (h *avatarHarness) chat(jid string) db.Row {
	h.t.Helper()
	r, err := h.db.Get(bg, "SELECT id, avatar_key, avatar_at, avatar_next_at FROM chats WHERE jid = ?", jid)
	if err != nil || r == nil {
		h.t.Fatalf("chat %s: %v", jid, err)
	}
	return r
}

func waError(code int, text string) error { return &StatusError{Status: code, Msg: text} }

func hello() w.Msg { return w.Text(w.DMPN(false), "halo", w.At("2026-11-16T02:00:00Z")) }

// checkCaps asserts the account's caps over request times.
func checkCaps(t *testing.T, times []int64) {
	t.Helper()
	slices.Sort(times)
	if len(times) > 400 {
		t.Errorf("%d requests in a day", len(times))
	}
	for _, at := range times {
		n := 0
		for _, x := range times {
			if x > at-Hour && x <= at {
				n++
			}
		}
		if n > 40 {
			t.Fatalf("%d requests in an hour", n)
		}
	}
	for i := 1; i < len(times); i++ {
		if times[i]-times[i-1] < 40_000 {
			t.Fatalf("two requests %d ms apart", times[i]-times[i-1])
		}
	}
}

/* ------------------------------------------------------ profile photos (avatars.test.ts) */

// Node: "steps aside for a backfill chat that's due, and wakes the backfill to take the slot"
func TestAvatarStepsAsideForTheBackfill(t *testing.T) {
	h := newAvatarHarness(t, nil, true)
	h.live(hello())
	if r, wait := h.step(); r != "backfill" || wait != YieldMs {
		t.Fatalf("%q %d", r, wait)
	}
	if h.backfill.wakes.Load() != 1 || len(h.asked) != 0 {
		t.Errorf("wakes %d, asked %v", h.backfill.wakes.Load(), h.asked)
	}
}

// Photos and the backfill take turns while the backfill has chats due: once
// the backfill has had a slot, the next one goes to photos.
func TestAvatarTakesTurnsWithTheBackfill(t *testing.T) {
	h := newAvatarHarness(t, nil, true)
	h.many(3, "62812")
	if r, _ := h.step(); r != "backfill" {
		t.Fatalf("first slot: %q", r)
	}
	for turn := range 3 {
		// The backfill sends on the shared pace.
		if h.pacer.Take(h.clock) != 0 {
			t.Fatalf("turn %d: backfill paced", turn)
		}
		h.clock += h.pacer.Wait(h.clock)
		if r, _ := h.step(); r != "stored" || len(h.asked) != turn+1 {
			t.Fatalf("turn %d: %q, asked %v", turn, r, h.asked)
		}
		h.clock += h.pacer.Wait(h.clock)
		if r, wait := h.step(); r != "backfill" || wait != YieldMs {
			t.Fatalf("turn %d: after a photo %q %d", turn, r, wait)
		}
	}
}

// A backfill resting between requests doesn't hold its turn: photos take it.
func TestAvatarTakesTheTurnWhileBackfillRests(t *testing.T) {
	h := newAvatarHarness(t, nil, true)
	h.live(hello())
	h.backfill.resting.Store(Hour)
	if r, _ := h.step(); r != "stored" || len(h.asked) != 1 || h.backfill.wakes.Load() != 0 {
		t.Errorf("%q, asked %v, wakes %d", r, h.asked, h.backfill.wakes.Load())
	}
}

// A backfill request still waiting for its answer doesn't hold photos back.
func TestAvatarSendsWhileBackfillAwaitsAnswer(t *testing.T) {
	h := newAvatarHarness(t, nil, true)
	h.live(hello())
	h.pacer.Take(h.clock) // the backfill's request, now out
	h.finishBackfill()
	h.clock += h.pacer.Wait(h.clock)
	if r, _ := h.step(); r != "stored" || len(h.asked) != 1 {
		t.Errorf("%q, asked %v", r, h.asked)
	}
}

// Over a day with 300 chats always due for backfill, photos get about half the slots.
func TestAvatarDayBesideABusyBackfill(t *testing.T) {
	h := newAvatarHarness(t, nil, true)
	h.many(300, "62812")
	var times []int64
	backfillSent := 0
	for end := morning + Day; h.clock < end; {
		if h.pacer.Wait(h.clock) == 0 && h.pacer.Taken() == h.av.lastTurn.Load() && h.pacer.Take(h.clock) == 0 {
			// A fake backfill that always has a chat due and takes every slot photos give it.
			times = append(times, h.clock)
			backfillSent++
			continue
		}
		before := len(h.asked)
		_, wait := h.step()
		if len(h.asked) > before {
			times = append(times, h.clock)
		}
		h.clock += max(wait, 1)
	}
	photos := len(h.asked)
	if photos < 100 || backfillSent < 100 || photos-backfillSent > 1 || backfillSent-photos > 1 {
		t.Errorf("%d photos, %d backfill requests", photos, backfillSent)
	}
	checkCaps(t, times)
}

// Node: "takes the slots the backfill leaves idle while its chats wait out a retry"
func TestAvatarTakesIdleSlots(t *testing.T) {
	h := newAvatarHarness(t, nil, true)
	h.live(hello())
	h.backfillRetryIn(30 * Minute)
	if r, _ := h.step(); r != "stored" || h.backfill.wakes.Load() != 0 {
		t.Fatalf("%q, wakes %d", r, h.backfill.wakes.Load())
	}
	// Once the retry is due, the backfill goes first again.
	h.clock += 30 * Minute
	h.exec("UPDATE chats SET avatar_next_at = 0")
	if r, _ := h.step(); r != "backfill" || len(h.asked) != 1 {
		t.Errorf("%q, asked %v", r, h.asked)
	}
}

// Node: "over a day beside a backfill of 300 chats in retry: photos fill in, caps hold for both"
func TestAvatarDayBesideABackfill(t *testing.T) {
	h := newAvatarHarness(t, nil, true)
	h.many(300, "62812")
	var times []int64
	end := morning + Day
	backfillSent := 0
	for h.clock < end {
		h.backfillRetryIn(30 * Minute)
		slotEnd := h.clock + 30*Minute
		h.exec("UPDATE chats SET backfill_at = 0 WHERE id IN (SELECT id FROM chats WHERE backfill = 'pending' ORDER BY id LIMIT 5)")
		due := 5
		for h.clock < slotEnd && h.clock < end {
			// A fake backfill: 5 chats due every 30 minutes, each sent on the shared pace.
			if due > 0 && h.pacer.Take(h.clock) == 0 {
				times = append(times, h.clock)
				backfillSent++
				due--
				if due == 0 {
					h.backfillRetryIn(slotEnd - h.clock)
				}
				continue
			}
			before := len(h.asked)
			_, wait := h.step()
			if len(h.asked) > before {
				times = append(times, h.clock)
			}
			h.clock += max(wait, 1)
		}
	}
	if backfillSent <= 50 {
		t.Errorf("%d backfill requests", backfillSent)
	}
	if len(h.asked) <= 150 {
		t.Errorf("%d photo lookups", len(h.asked))
	}
	checkCaps(t, times)
}

// Node: "stores the photo by content hash and records the key, the time and a refresh 6 to 8 days out"
func TestAvatarStoresByHash(t *testing.T) {
	h := newAvatarHarness(t, nil, true)
	h.live(hello())
	h.finishBackfill()
	r, wait := h.step()
	if r != "stored" || !slices.Equal(h.asked, []string{w.CustomerPNJID}) {
		t.Fatalf("%q, asked %v", r, h.asked)
	}
	if len(h.objects.puts) != 1 || !regexp.MustCompile(`^avatars/vorneo/[0-9a-f]{64}$`).MatchString(h.objects.puts[0].key) || h.objects.puts[0].mime != "image/jpeg" {
		t.Fatalf("puts %v", h.objects.puts)
	}
	row := h.chat(w.CustomerPNJID)
	if db.Str(row, "avatar_key") != h.objects.puts[0].key || db.Int(row, "avatar_at") != morning {
		t.Errorf("row %v", row)
	}
	if next := db.Int(row, "avatar_next_at") - morning; next < RefreshMinMs || next > RefreshMaxMs {
		t.Errorf("refresh in %d h", next/Hour)
	}
	// The pace sets the next gap: a random 40 to 100 s.
	if wait < 40_000 || wait >= 100_000 {
		t.Errorf("wait %d", wait)
	}
	// Nothing else is due until the refresh.
	h.clock += wait
	if r, _ := h.step(); r != "idle" {
		t.Errorf("%q before the refresh", r)
	}
	h.clock += RefreshMaxMs
	if r, _ := h.step(); r != "stored" || len(h.asked) != 2 {
		t.Errorf("%q, asked %v", r, h.asked)
	}
}

// Node: "asks a DM under its LID when known, and a group under the group JID"
func TestAvatarAsksUnderLIDAndGroupJID(t *testing.T) {
	h := newAvatarHarness(t, nil, true)
	h.live(
		w.Text(w.DMLID(false, true), "pagi", w.At("2026-11-16T01:00:00Z")),
		w.Text(w.Key{Chat: w.Group, Participant: w.OtherPNJID}, "rapat", w.At("2026-11-16T03:00:00Z")),
	)
	h.finishBackfill()
	for range 2 {
		_, wait := h.step()
		h.clock += wait
	}
	// Newest chat first.
	if !slices.Equal(h.asked, []string{w.Group, w.CustomerLIDJID}) {
		t.Errorf("asked %v", h.asked)
	}
}

// Node: "records a hidden or missing photo as none, and doesn't ask again until the refresh"
func TestAvatarHiddenOrMissingIsNone(t *testing.T) {
	answers := map[string]func(string) (string, error){
		"401":    func(string) (string, error) { return "", waError(401, "not-authorized") },
		"404":    func(string) (string, error) { return "", waError(404, "item-not-found") },
		"no url": func(string) (string, error) { return "", nil },
	}
	for name, answer := range answers {
		t.Run(name, func(t *testing.T) {
			h := newAvatarHarness(t, answer, true)
			h.live(hello())
			h.finishBackfill()
			r, wait := h.step()
			if r != "none" {
				t.Fatalf("%q", r)
			}
			row := h.chat(w.CustomerPNJID)
			if row["avatar_key"] != nil || db.Int(row, "avatar_at") != morning || db.Int(row, "avatar_next_at")-morning < RefreshMinMs {
				t.Errorf("row %v", row)
			}
			h.clock += wait
			if r, _ := h.step(); r != "idle" || len(h.objects.puts) != 0 {
				t.Errorf("%q, puts %v", r, h.objects.puts)
			}
		})
	}
}

// Node: "keeps a stored photo when a refresh gets no answer, and tries again 12 hours later"
func TestAvatarKeepsPhotoOnFailedRefresh(t *testing.T) {
	fail := false
	h := newAvatarHarness(t, func(string) (string, error) {
		if fail {
			return "", waError(408, "Timed Out")
		}
		return "https://pps.whatsapp.net/a.jpg", nil
	}, true)
	h.live(hello())
	h.finishBackfill()
	h.step()
	stored := db.Str(h.chat(w.CustomerPNJID), "avatar_key")
	fail = true
	h.clock += RefreshMaxMs
	if r, _ := h.step(); r != "failed" {
		t.Fatalf("%q", r)
	}
	row := h.chat(w.CustomerPNJID)
	if db.Str(row, "avatar_key") != stored || db.Int(row, "avatar_next_at") != h.clock+AvatarRetryMs {
		t.Errorf("row %v", row)
	}
}

// Node: "stops all lookups for 6 hours when WhatsApp says rate-overlimit"
func TestAvatarRateOverlimit(t *testing.T) {
	h := newAvatarHarness(t, func(string) (string, error) { return "", waError(429, "rate-overlimit") }, true)
	h.live(hello(), w.Text(w.Key{Chat: w.OtherPNJID}, "x", w.At("2026-11-16T01:00:00Z")))
	h.finishBackfill()
	if r, wait := h.step(); r != "limited" || wait != LimitedMs {
		t.Fatalf("%q %d", r, wait)
	}
	h.clock += Hour
	if r, _ := h.step(); r != "limited" || len(h.asked) != 1 {
		t.Errorf("%q, asked %v", r, h.asked)
	}
}

// Node: "does nothing while the socket is down"
func TestAvatarOffline(t *testing.T) {
	h := newAvatarHarness(t, nil, false)
	h.live(hello())
	h.finishBackfill()
	if r, _ := h.step(); r != "offline" || len(h.asked) != 0 {
		t.Errorf("%q, asked %v", r, h.asked)
	}
}

// Node: "shares the pace with the backfill: a history request just made holds the next photo"
func TestAvatarSharesThePace(t *testing.T) {
	h := newAvatarHarness(t, nil, true)
	h.live(hello())
	h.finishBackfill()
	h.pacer.Sent(h.clock) // the backfill's last request
	r, wait := h.step()
	if r != "paced" || wait < 40_000 || wait >= 100_000 || len(h.asked) != 0 {
		t.Errorf("%q %d, asked %v", r, wait, h.asked)
	}
}

// Node: "over a day of 600 chats: at most 40 an hour, 400 a day, gaps of 40 s or more, nothing at night"
func TestAvatarDayOf600Chats(t *testing.T) {
	h := newAvatarHarness(t, nil, true)
	h.many(600, "62811")
	h.finishBackfill()
	var times []int64
	end := morning + Day
	for h.clock < end {
		before := len(h.asked)
		_, wait := h.step()
		if len(h.asked) > before {
			times = append(times, h.clock)
		}
		h.clock += max(wait, 1)
	}
	if len(times) <= 100 || len(times) > 400 {
		t.Errorf("%d lookups", len(times))
	}
	checkCaps(t, times)
	for _, at := range times {
		hour := ((at + 8*Hour) % Day) / Hour
		if hour < 6 || hour >= 23 {
			t.Fatalf("lookup at %d:00 WITA", hour)
		}
	}
}

/* ---------------------------------------------------------------------- FetchPicture */

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func respond(body []byte, headers map[string]string, status int) *http.Client {
	return &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		h := http.Header{}
		for k, v := range headers {
			h.Set(k, v)
		}
		return &http.Response{StatusCode: status, Header: h, Body: io.NopCloser(bytes.NewReader(body)), Request: r}, nil
	})}
}

// Node: "downloads a JPEG from WhatsApp's CDN with WhatsApp Web's origin"
func TestFetchPictureDownloadsAJPEG(t *testing.T) {
	var sent http.Header
	c := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		sent = r.Header
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"image/jpeg"}}, Body: io.NopCloser(bytes.NewReader(jpeg)), Request: r}, nil
	})}
	body, typ, err := FetchPicture(bg, c, "https://pps.whatsapp.net/v/t61/x.jpg?oe=1", AvatarMaxBytes)
	if err != nil || typ != "image/jpeg" || !bytes.Equal(body, jpeg) {
		t.Fatalf("%v %q %v", body, typ, err)
	}
	if sent.Get("origin") != "https://web.whatsapp.com" {
		t.Errorf("origin %q", sent.Get("origin"))
	}
}

// Node: "refuses other hosts, non-images, errors and oversized photos"
func TestFetchPictureRefuses(t *testing.T) {
	ok := respond(jpeg, map[string]string{"content-type": "image/jpeg"}, 200)
	cases := []struct {
		url    string
		c      *http.Client
		max    int64
		expect string
	}{
		{"https://evil.example/x.jpg", ok, AvatarMaxBytes, "not a WhatsApp photo URL"},
		{"http://pps.whatsapp.net/x.jpg", ok, AvatarMaxBytes, "not a WhatsApp photo URL"},
		{"https://pps.whatsapp.net.evil.example/x.jpg", ok, AvatarMaxBytes, "not a WhatsApp photo URL"},
		{"https://pps.whatsapp.net/x", respond(jpeg, map[string]string{"content-type": "text/html"}, 200), AvatarMaxBytes, "not an image"},
		{"https://pps.whatsapp.net/x", respond(nil, nil, 403), AvatarMaxBytes, "HTTP 403"},
		{"https://pps.whatsapp.net/x", respond(make([]byte, 20), map[string]string{"content-type": "image/jpeg"}, 200), 10, "too big"},
		{"https://pps.whatsapp.net/x", respond(nil, map[string]string{"content-type": "image/png"}, 200), AvatarMaxBytes, "empty photo"},
		{"https://pps.whatsapp.net/x", respond(nil, map[string]string{"location": "https://pps.whatsapp.net/y"}, 302), AvatarMaxBytes, "redirects are refused"},
	}
	for _, c := range cases {
		_, _, err := FetchPicture(bg, c.c, c.url, c.max)
		if err == nil || !strings.Contains(err.Error(), c.expect) {
			t.Errorf("%s: %v, want %q", c.url, err, c.expect)
		}
	}
}

// Node: "reads WhatsApp's error code from Baileys' errors"
// Go: reads WhatsApp's error code from a StatusError.
func TestFetchPictureReadsTheCodeFromAStatusError(t *testing.T) {
	if statusOf(waError(401, "not-authorized")) != 401 {
		t.Error("401")
	}
	if statusOf(fmt.Errorf("lookup: %w", waError(408, "x"))) != 408 {
		t.Error("wrapped 408")
	}
	if statusOf(errors.New("x")) != 0 {
		t.Error("plain error")
	}
}
