package objects

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zakiego/wa-hub/internal/accounts"
)

func ms(s string) int64 {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t.UnixMilli()
}

var (
	testKey   = MediaKey("vorneo", ms("2026-11-13T01:00:00Z"), strings.Repeat("d", 64))
	testBytes = func() []byte {
		b := make([]byte, 100)
		for i := range b {
			b[i] = byte(i)
		}
		return b
	}()
)

func readAll(t *testing.T, r *Response) []byte {
	t.Helper()
	defer r.Body.Close()
	b, err := io.ReadAll(r.Body)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func localWith(t *testing.T, contentType string) Store {
	t.Helper()
	s := NewLocal(t.TempDir())
	if err := s.Put(t.Context(), testKey, testBytes, contentType); err != nil {
		t.Fatal(err)
	}
	return s
}

func get(t *testing.T, s Store, key string, o GetOptions) *Response {
	t.Helper()
	r, err := s.Get(t.Context(), key, o)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// Node: "returns the whole object with its type, length and a quoted etag".
func TestLocalReturnsTheWholeObject(t *testing.T) {
	s := localWith(t, "image/jpeg")
	if !KeyRe.MatchString(testKey) || testKey != "media/vorneo/2026/11/"+strings.Repeat("d", 64) {
		t.Fatalf("MediaKey = %s", testKey)
	}
	r := get(t, s, testKey, GetOptions{})
	if r.Status != 200 || r.Header.Get("Content-Type") != "image/jpeg" || r.Header.Get("Content-Length") != "100" {
		t.Errorf("status %d, headers %v", r.Status, r.Header)
	}
	if !regexp.MustCompile(`^"[0-9a-f]{32}"$`).MatchString(r.Header.Get("ETag")) {
		t.Errorf("etag = %q", r.Header.Get("ETag"))
	}
	if r.Header.Get("Content-Range") != "" {
		t.Errorf("content-range = %q", r.Header.Get("Content-Range"))
	}
	if b := readAll(t, r); !reflect.DeepEqual(b, testBytes) {
		t.Errorf("body = %v", b)
	}
}

// Node: "serves a single byte range as 206, in all three forms".
func TestLocalServesAByteRange(t *testing.T) {
	s := localWith(t, "audio/ogg")
	cases := []struct {
		rng, contentRange string
		want              []byte
	}{
		{"bytes=10-14", "bytes 10-14/100", []byte{10, 11, 12, 13, 14}},
		{"bytes=97-", "bytes 97-99/100", []byte{97, 98, 99}},
		{"bytes=-2", "bytes 98-99/100", []byte{98, 99}},
		{"bytes=95-500", "bytes 95-99/100", []byte{95, 96, 97, 98, 99}},
	}
	for _, c := range cases {
		r := get(t, s, testKey, GetOptions{Range: c.rng})
		if r.Status != 206 || r.Header.Get("Content-Range") != c.contentRange {
			t.Errorf("%s: status %d, content-range %q", c.rng, r.Status, r.Header.Get("Content-Range"))
		}
		if r.Header.Get("Content-Length") != strconv.Itoa(len(c.want)) {
			t.Errorf("%s: content-length %q", c.rng, r.Header.Get("Content-Length"))
		}
		if b := readAll(t, r); !reflect.DeepEqual(b, c.want) {
			t.Errorf("%s: body %v", c.rng, b)
		}
	}
}

// Node: "refuses a range past the end, and ignores one it doesn't understand".
func TestLocalRefusesARangePastTheEnd(t *testing.T) {
	s := localWith(t, "audio/ogg")
	past := get(t, s, testKey, GetOptions{Range: "bytes=100-"})
	if past.Status != 416 || past.Header.Get("Content-Range") != "bytes */100" {
		t.Errorf("past: %d %v", past.Status, past.Header)
	}
	for _, rng := range []string{"bytes=0-1,5-6", "items=0-1"} {
		if r := get(t, s, testKey, GetOptions{Range: rng}); r.Status != 200 {
			t.Errorf("%s: status %d", rng, r.Status)
		}
	}
	if _, _, k := ParseRange("bytes=-", 100); k != None {
		t.Errorf("bytes=- is %v", k)
	}
	if _, _, k := ParseRange("bytes=-0", 100); k != Unsatisfiable {
		t.Errorf("bytes=-0 is %v", k)
	}
	if _, _, k := ParseRange("bytes=99999999999999999999-", 100); k != Unsatisfiable {
		t.Errorf("a start past int64 is %v", k)
	}
}

// Node: "answers 304 when the etag matches, and 404 for a missing key".
func TestLocalAnswers304And404(t *testing.T) {
	s := localWith(t, "image/jpeg")
	etag := get(t, s, testKey, GetOptions{}).Header.Get("ETag")
	for _, inm := range []string{etag, "W/" + etag, `"other", ` + etag, "*"} {
		r := get(t, s, testKey, GetOptions{IfNoneMatch: inm})
		if r.Status != 304 || r.Header.Get("ETag") != etag {
			t.Errorf("%s: status %d, etag %q", inm, r.Status, r.Header.Get("ETag"))
		}
		if b := readAll(t, r); len(b) != 0 {
			t.Errorf("%s: body %q", inm, b)
		}
	}
	if r := get(t, s, testKey, GetOptions{IfNoneMatch: `"other"`}); r.Status != 200 {
		t.Errorf("other etag: status %d", r.Status)
	}
	if r := get(t, s, MediaKey("vorneo", 0, strings.Repeat("e", 64)), GetOptions{}); r.Status != 404 || r.Body == nil {
		t.Errorf("missing: status %d", r.Status)
	}
}

// Node: "keeps a key inside its folder".
func TestLocalKeepsAKeyInsideItsFolder(t *testing.T) {
	s := NewLocal(t.TempDir())
	err := s.Put(t.Context(), "../escape", []byte("x"), "text/plain")
	if err == nil || !strings.Contains(err.Error(), "escapes the store") {
		t.Fatalf("err = %v", err)
	}
}

type seenRequest struct {
	url, method string
	headers     map[string]string
}

// Node: "puts and gets through the REST object API with the bearer".
func TestLumbungPutsAndGetsWithTheBearer(t *testing.T) {
	var (
		mu   sync.Mutex
		seen []seenRequest
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		h := map[string]string{}
		for _, k := range []string{"Authorization", "Content-Type", "Content-Length", "Range", "If-None-Match"} {
			if v := r.Header.Get(k); v != "" {
				h[k] = v
			}
		}
		if r.Method == http.MethodPut {
			b, _ := io.ReadAll(r.Body)
			h["Content-Length"] = strconv.Itoa(len(b))
		}
		seen = append(seen, seenRequest{r.URL.RequestURI(), r.Method, h})
		mu.Unlock()
		if r.Method == http.MethodPut {
			w.Write([]byte("{}"))
			return
		}
		w.WriteHeader(206)
		w.Write([]byte("ok"))
	}))
	defer srv.Close()
	s := NewLumbung(srv.URL+"/", "vorneo-wa", "t0k", srv.Client())
	if s.Label() != "lumbung bucket vorneo-wa" {
		t.Errorf("label = %s", s.Label())
	}
	if err := s.Put(t.Context(), testKey, []byte{1, 2, 3}, "image/jpeg"); err != nil {
		t.Fatal(err)
	}
	r := get(t, s, testKey, GetOptions{Range: "bytes=0-1", IfNoneMatch: `"x"`})
	if r.Status != 206 || string(readAll(t, r)) != "ok" {
		t.Errorf("get status %d", r.Status)
	}
	u := "/v1/buckets/vorneo-wa/object?key=" + url.QueryEscape(testKey)
	want := []seenRequest{
		{u, "PUT", map[string]string{"Authorization": "Bearer t0k", "Content-Type": "image/jpeg", "Content-Length": "3"}},
		{u, "GET", map[string]string{"Authorization": "Bearer t0k", "Range": "bytes=0-1", "If-None-Match": `"x"`}},
	}
	if !reflect.DeepEqual(seen, want) {
		t.Errorf("seen = %+v\nwant %+v", seen, want)
	}
}

// Node: "throws on a failed upload, so the media queue retries".
func TestLumbungFailedUploadIsAnError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(507)
		w.Write([]byte(`{"code":"bucket_size_limit"}`))
	}))
	defer srv.Close()
	s := NewLumbung(srv.URL, "vorneo-wa", "t0k", srv.Client())
	err := s.Put(t.Context(), testKey, []byte("x"), "text/plain")
	if err == nil || !regexp.MustCompile(`HTTP 507 .*bucket_size_limit`).MatchString(err.Error()) {
		t.Fatalf("err = %v", err)
	}
}

// Node: "keep their media apart, keyed by account" (test/isolation.test.ts),
// with the folder and bucket labels from "get their own file and their own
// media folder without Lumbung" and "get their own Lumbung database, bucket
// and token".
func TestAccountsKeepTheirMediaApart(t *testing.T) {
	vorneo := accounts.Of("vorneo", func(a *accounts.Account) { a.Lumbung, a.Database, a.Bucket = true, "vorneo-wa", "vorneo-wa" })
	personal := accounts.Of("personal", func(a *accounts.Account) { a.Lumbung = true })
	dataDir := t.TempDir()
	local := func(k string) string {
		if k == "DATA_DIR" {
			return dataDir
		}
		return ""
	}
	vo, po := For(local, vorneo), For(local, personal)
	if !strings.HasSuffix(vo.Label(), "/vorneo/media-store") || !strings.HasSuffix(po.Label(), "/personal/media-store") {
		t.Errorf("labels = %s, %s", vo.Label(), po.Label())
	}
	k := MediaKey("vorneo", ms("2026-11-13T06:00:00Z"), strings.Repeat("a", 64))
	if err := vo.Put(t.Context(), k, []byte("bytes"), "text/plain"); err != nil {
		t.Fatal(err)
	}
	if r := get(t, vo, k, GetOptions{}); r.Status != 200 {
		t.Errorf("own store: %d", r.Status)
	}
	if r := get(t, po, k, GetOptions{}); r.Status != 404 {
		t.Errorf("other store: %d", r.Status)
	}
	remote := func(k string) string {
		if k == "LUMBUNG_URL" {
			return "http://lumbung:4805/"
		}
		return ""
	}
	if For(remote, vorneo).Label() != "lumbung bucket vorneo-wa" || For(remote, personal).Label() != "lumbung bucket wa-personal" {
		t.Error("Lumbung bucket labels")
	}
	if a := AvatarKey("vorneo", strings.Repeat("b", 64)); !KeyRe.MatchString(a) {
		t.Errorf("AvatarKey %s does not match KeyRe", a)
	}
}
