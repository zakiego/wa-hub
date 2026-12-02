package ingest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/zakiego/wa-hub/internal/db"
	"github.com/zakiego/wa-hub/internal/event"
	"github.com/zakiego/wa-hub/internal/objects"
	"github.com/zakiego/wa-hub/internal/store"
	w "github.com/zakiego/wa-hub/internal/watest"
)

var jpeg = []byte{0xff, 0xd8, 0xff, 0xe0, 1, 2, 3}

type put struct {
	key, mime string
	size      int
}

type fakeObjects struct{ puts []put }

func (f *fakeObjects) Label() string { return "fake" }
func (f *fakeObjects) Put(_ context.Context, key string, body []byte, mime string) error {
	f.puts = append(f.puts, put{key, mime, len(body)})
	return nil
}
func (f *fakeObjects) Get(context.Context, string, objects.GetOptions) (*objects.Response, error) {
	return nil, errors.New("not here")
}

type mediaHarness struct {
	t       *testing.T
	db      db.DB
	store   *store.Store
	queue   *MediaQueue
	objects *fakeObjects
	sources [][]byte
}

func newMediaHarness(t *testing.T, download func(src []byte) ([]byte, error), reupload bool) *mediaHarness {
	t.Helper()
	d := w.FreshDB(t, "vorneo")
	h := &mediaHarness{t: t, db: d, store: store.New(d, true, "all"), objects: &fakeObjects{}}
	h.queue = NewMediaQueue(MediaOptions{
		DB: d, Objects: h.objects, Account: "vorneo", Reupload: reupload, Log: func(string) {},
		Now: func() int64 { return morning },
		Download: func(_ context.Context, src []byte) ([]byte, error) {
			h.sources = append(h.sources, src)
			return download(src)
		},
	})
	return h
}

func (h *mediaHarness) live(m w.Msg) {
	h.t.Helper()
	if _, err := h.store.Ingest(bg, event.KindMessage, m.Payload(h.t), morning); err != nil {
		h.t.Fatal(err)
	}
}

// history ingests two history photos, a day apart, as the reupload tests do.
func (h *mediaHarness) history() {
	h.t.Helper()
	hs := w.History([]w.Msg{
		w.Image(w.DMPN(false), "Lama", w.At("2026-09-28T02:00:00Z")),
		w.Image(w.DMPN(false), "Lebih baru", w.At("2026-09-29T02:00:00Z")),
	}, w.HistoryOpts{})
	for _, p := range w.HistoryPayloads(h.t, hs) {
		if _, err := h.store.Ingest(bg, event.KindHistory, p, morning); err != nil {
			h.t.Fatal(err)
		}
	}
}

func (h *mediaHarness) rows() []db.Row {
	h.t.Helper()
	rs, err := h.db.All(bg, "SELECT id, status, error, source, object_key, bytes, attempts, reupload_tries FROM media ORDER BY id")
	if err != nil {
		h.t.Fatal(err)
	}
	return rs
}

func (h *mediaHarness) runOnce(now int64) *int {
	h.t.Helper()
	p, err := h.queue.RunOnce(bg, now)
	if err != nil {
		h.t.Fatal(err)
	}
	return p
}

func cdnError(status int) error {
	return fmt.Errorf("download: %w", &StatusError{Status: status, Msg: "Failed to fetch stream from https://mmg.whatsapp.net/x"})
}

/* ----------------------------------------------------- media queue (ingestor.test.ts) */

// A skipped kind that reaches the queue (asked for on demand, or queued before
// the policy changed) becomes a placeholder without a download.
func TestMediaSkippedKindIsNeverDownloaded(t *testing.T) {
	h := newMediaHarness(t, func([]byte) ([]byte, error) { return jpeg, nil }, false)
	h.queue.o.Skip = []string{"video"}
	h.live(w.Video(w.DMPN(false), w.At("2026-11-13T01:00:00Z")))
	h.live(w.Image(w.DMPN(false), "", w.At("2026-11-13T01:01:00Z")))
	h.runOnce(morning)
	h.runOnce(morning)
	rs := h.rows()
	if db.Str(rs[0], "status") != "placeholder" || db.Str(rs[0], "error") != "not kept: the account's media policy skips video" || rs[0]["source"] != nil {
		t.Errorf("video row %v", rs[0])
	}
	if db.Str(rs[1], "status") != "stored" || len(h.sources) != 1 || len(h.objects.puts) != 1 {
		t.Errorf("image row %v, downloads %d, puts %d", rs[1], len(h.sources), len(h.objects.puts))
	}
}

// Node: "stores bytes under their hash and drops the kept source"
func TestMediaStoresBytesUnderTheirHash(t *testing.T) {
	h := newMediaHarness(t, func([]byte) ([]byte, error) { return []byte{9, 9, 9}, nil }, false)
	h.live(w.Image(w.DMPN(false), "", w.At("2026-11-13T01:00:00Z")))
	if p := h.runOnce(morning); p == nil || *p != 0 {
		t.Fatalf("priority %v", p)
	}
	r := h.rows()[0]
	if db.Str(r, "status") != "stored" || r["source"] != nil || db.Int(r, "bytes") != 3 {
		t.Errorf("row %v", r)
	}
	key := db.Str(r, "object_key")
	if !regexp.MustCompile(`^media/vorneo/2026/11/[0-9a-f]{64}$`).MatchString(key) {
		t.Errorf("key %q", key)
	}
	if len(h.objects.puts) != 1 || h.objects.puts[0] != (put{key, "image/jpeg", 3}) {
		t.Errorf("puts %v", h.objects.puts)
	}
	if p := h.runOnce(morning); p != nil {
		t.Errorf("a second item: %v", *p)
	}
}

// Node: "media gone from the CDN becomes a placeholder; other errors retry, then fail"
func TestMediaGoneBecomesPlaceholderOthersRetryThenFail(t *testing.T) {
	status := 410
	h := newMediaHarness(t, func([]byte) ([]byte, error) { return nil, cdnError(status) }, false)
	h.live(w.Image(w.DMPN(false), "", w.At("2026-11-13T01:00:00Z")))
	h.runOnce(morning)
	if s := db.Str(h.rows()[0], "status"); s != "placeholder" {
		t.Fatalf("status %q", s)
	}
	status = 500
	h.live(w.Image(w.DMPN(false), "", w.At("2026-11-13T01:01:00Z")))
	now := morning
	for range 10 {
		h.runOnce(now)
		now += 24 * Hour
	}
	last := h.rows()[1]
	if db.Str(last, "status") != "failed" || db.Int(last, "attempts") != 6 {
		t.Errorf("row %v", last)
	}
}

/* ------------------------------------- an expired CDN link in the media queue (reupload.test.ts) */

// Node: "reads the status off Baileys' Boom, which has no `status`"
// Go: reads the status off a StatusError, wrapped or not.
func TestMediaReadsTheStatusOffAStatusError(t *testing.T) {
	if s := statusOf(cdnError(403)); s != 403 {
		t.Errorf("wrapped: %d", s)
	}
	if s := statusOf(&StatusError{Status: 410}); s != 410 {
		t.Errorf("bare: %d", s)
	}
	if s := statusOf(errors.New("fetch failed")); s != 0 {
		t.Errorf("plain: %d", s)
	}
}

// Node: "waits for the phone on <status> instead of retrying the same link"
func TestMediaExpiredWaitsForThePhone(t *testing.T) {
	for _, status := range []int{403, 404, 410} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			h := newMediaHarness(t, func([]byte) ([]byte, error) { return nil, cdnError(status) }, true)
			h.history()
			h.runOnce(morning)
			r := h.rows()[0]
			if db.Str(r, "status") != "expired" {
				t.Fatalf("status %q", db.Str(r, "status"))
			}
			if !strings.Contains(db.Str(r, "error"), fmt.Sprintf("link expired (%d)", status)) {
				t.Errorf("error %q", db.Str(r, "error"))
			}
			if r["source"] == nil {
				t.Error("the source is kept so the phone can be asked")
			}
		})
	}
}

// Node: "becomes a placeholder at once when re-upload is off"
func TestMediaExpiredPlaceholderWhenReuploadOff(t *testing.T) {
	h := newMediaHarness(t, func([]byte) ([]byte, error) { return nil, cdnError(403) }, false)
	h.history()
	h.runOnce(morning)
	r := h.rows()[0]
	if db.Str(r, "status") != "placeholder" || r["source"] != nil || !strings.Contains(db.Str(r, "error"), "gone from the WhatsApp CDN (403)") {
		t.Errorf("row %v", r)
	}
}

// Node: "stops asking after MAX_REUPLOADS and says how often the phone was asked"
func TestMediaStopsAskingAfterMaxReuploads(t *testing.T) {
	h := newMediaHarness(t, func([]byte) ([]byte, error) { return nil, cdnError(403) }, true)
	h.history()
	first := db.Int(h.rows()[0], "id")
	if _, err := h.db.Run(bg, "UPDATE media SET reupload_tries = ? WHERE id = ?", MaxReuploads, first); err != nil {
		t.Fatal(err)
	}
	h.runOnce(morning)
	r := h.rows()[0]
	if db.Str(r, "status") != "placeholder" || !strings.Contains(db.Str(r, "error"), fmt.Sprintf("phone asked %dx", MaxReuploads)) {
		t.Errorf("row %v", r)
	}
}

// Node: "still retries a network error with backoff"
func TestMediaRetriesANetworkError(t *testing.T) {
	h := newMediaHarness(t, func([]byte) ([]byte, error) { return nil, errors.New("fetch failed") }, true)
	h.history()
	h.runOnce(morning)
	r := h.rows()[0]
	if db.Str(r, "status") != "pending" || db.Int(r, "attempts") != 1 {
		t.Errorf("row %v", r)
	}
}

/* ------------------------------------------------------------------------ new */

// A Baileys image source exactly as test/fixtures.ts built it, after toJson.
const baileysImage = `{"key":{"remoteJid":"6280000000101@s.whatsapp.net","fromMe":false,"id":"3EB0000000000000000A"},` +
	`"messageTimestamp":1763000000,"pushName":"Pembeli Uji","message":{"imageMessage":{` +
	`"url":"https://mmg.whatsapp.net/v/t62.7118-24/fake.enc","mimetype":"image/jpeg",` +
	`"fileLength":{"low":48213,"high":0,"unsigned":true},"width":1280,"height":960,` +
	`"mediaKey":{"type":"Buffer","data":"AQIDBA=="},"directPath":"/v/t62.7118-24/fake.enc"}}}`

func TestSourceParsesABaileysImage(t *testing.T) {
	s, err := ParseSource([]byte(baileysImage))
	if err != nil {
		t.Fatal(err)
	}
	want := Source{V: 1, Chat: w.CustomerPNJID, Sender: w.CustomerPNJID, ID: "3EB0000000000000000A", Kind: "image",
		DirectPath: "/v/t62.7118-24/fake.enc", MediaKey: []byte{1, 2, 3, 4}, FileLength: 48213, Mime: "image/jpeg"}
	if fmt.Sprint(s) != fmt.Sprint(want) {
		t.Errorf("got %+v\nwant %+v", s, want)
	}
}

func TestSourceParsesAWrappedBaileysMessage(t *testing.T) {
	wrapped := `{"key":{"remoteJid":"120363000000000001@g.us","fromMe":false,"id":"X","participant":"6280000000102@s.whatsapp.net"},` +
		`"message":{"ephemeralMessage":{"message":{"viewOnceMessageV2":{"message":{"videoMessage":{` +
		`"mimetype":"video/mp4","fileLength":"5000000000","directPath":"/v/vid.enc",` +
		`"mediaKey":{"type":"Buffer","data":[7,8]},"fileEncSha256":{"type":"Buffer","data":"CQo="}}}}}}}}`
	s, err := ParseSource([]byte(wrapped))
	if err != nil {
		t.Fatal(err)
	}
	if s.Kind != "video" || !s.Group || s.Sender != w.OtherPNJID || s.FileLength != 5_000_000_000 ||
		!bytes.Equal(s.MediaKey, []byte{7, 8}) || !bytes.Equal(s.FileEncSha256, []byte{9, 10}) || s.DirectPath != "/v/vid.enc" {
		t.Errorf("got %+v", s)
	}
	long := `{"key":{"remoteJid":"a@s.whatsapp.net","id":"Y"},"message":{"documentMessage":{"directPath":"/d","mediaKey":"AQ==","fileLength":{"low":-1,"high":1}}}}`
	d, err := ParseSource([]byte(long))
	if err != nil || d.FileLength != 1<<33-1 || d.Kind != "document" {
		t.Errorf("long %+v %v", d, err)
	}
}

func TestSourceParsesTheFlatForm(t *testing.T) {
	m := w.Image(w.DMLID(false, true), "", w.At("2026-11-13T01:00:00Z"))
	h := newMediaHarness(t, func([]byte) ([]byte, error) { return jpeg, nil }, false)
	h.live(m)
	src := db.Str(h.rows()[0], "source")
	s, err := ParseSource([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if s.ID != m.Info.ID || s.Chat != w.CustomerLIDJID || s.Kind != "image" || !bytes.Equal(s.FileSha256, []byte{9, 10, 11, 12}) || s.FileLength != 48213 {
		t.Errorf("got %+v", s)
	}
	back, _ := ParseSource(s.JSON())
	if fmt.Sprint(back) != fmt.Sprint(s) {
		t.Errorf("round trip %+v", back)
	}
	if _, err := ParseSource([]byte(`{"hello":1}`)); err == nil {
		t.Error("parsed junk")
	}
}

func TestMediaDownloadsABaileysSourceInTheFlatForm(t *testing.T) {
	h := newMediaHarness(t, func([]byte) ([]byte, error) { return jpeg, nil }, false)
	h.live(w.Image(w.DMPN(false), "", w.At("2026-11-13T01:00:00Z")))
	if _, err := h.db.Run(bg, "UPDATE media SET source = ?", baileysImage); err != nil {
		t.Fatal(err)
	}
	h.runOnce(morning)
	if s := db.Str(h.rows()[0], "status"); s != "stored" {
		t.Fatalf("status %q", s)
	}
	got, err := ParseSource(h.sources[0])
	if err != nil || !strings.HasPrefix(string(h.sources[0]), `{"v":1`) || got.DirectPath != "/v/t62.7118-24/fake.enc" {
		t.Errorf("downloaded from %s (%v)", h.sources[0], err)
	}
}

func TestMediaUnreadableSourceKeepsTheRow(t *testing.T) {
	h := newMediaHarness(t, func([]byte) ([]byte, error) { return jpeg, nil }, false)
	h.live(w.Image(w.DMPN(false), "", w.At("2026-11-13T01:00:00Z")))
	if _, err := h.db.Run(bg, `UPDATE media SET source = '{"key":{},"message":{"pollCreationMessage":{}}}'`); err != nil {
		t.Fatal(err)
	}
	h.runOnce(morning)
	r := h.rows()[0]
	if db.Str(r, "status") != "pending" || r["source"] == nil || !strings.HasPrefix(db.Str(r, "error"), "unreadable source: ") {
		t.Errorf("row %v", r)
	}
	if len(h.sources) != 0 {
		t.Error("downloaded an unreadable source")
	}
}

func TestMediaOfflineLeavesTheItem(t *testing.T) {
	h := newMediaHarness(t, func([]byte) ([]byte, error) { return nil, ErrOffline }, false)
	h.live(w.Image(w.DMPN(false), "", w.At("2026-11-13T01:00:00Z")))
	if _, err := h.queue.RunOnce(bg, morning); !errors.Is(err, ErrOffline) {
		t.Fatalf("err %v", err)
	}
	r := h.rows()[0]
	if db.Str(r, "status") != "pending" || db.Int(r, "attempts") != 0 {
		t.Errorf("row %v", r)
	}
}
