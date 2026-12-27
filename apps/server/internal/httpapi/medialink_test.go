package httpapi

import (
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/zakiego/wa-hub/internal/db"
	"github.com/zakiego/wa-hub/internal/medialink"
	"github.com/zakiego/wa-hub/internal/objects"
)

const pdfBody = "%PDF-1.7 made up for this test"

// storedPDF turns vorneo's photo message into a stored PDF and gives its message id.
func storedPDF(t *testing.T, h *mcpHub, filename string) int64 {
	t.Helper()
	img, _ := h.v.DB.Get(bg, "SELECT id, message_id FROM media WHERE kind = 'image'")
	k := objects.MediaKey("vorneo", NOW, strings.Repeat("d", 64))
	h.v.Objects.Put(bg, k, []byte(pdfBody), "application/pdf")
	h.v.DB.Run(bg, "UPDATE media SET status = 'stored', object_key = ?, kind = 'document', mime = 'application/pdf', bytes = ?, filename = ? WHERE id = ?", k, len(pdfBody), filename, db.Int(img, "id"))
	return db.Int(img, "message_id")
}

func fetch(t *testing.T, method, u string) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequest(method, u, nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res, string(b)
}

func TestMediaLinkDownloadsOnceWithNoLogin(t *testing.T) {
	var logs []string
	h := newMCPHub(t, nil, func(o *Options) { o.Log = func(l string) { logs = append(logs, l) } })
	id := storedPDF(t, h, "Profil Kebun é.pdf")
	r := callTool(t, h.connect(h.vorneoOnly), "get_media_link", map[string]any{"account": "vorneo", "message_id": id})
	if r.IsError {
		t.Fatal(textOf(r))
	}
	sc := r.StructuredContent.(map[string]any)
	link := sc["url"].(string)
	if !strings.HasPrefix(link, h.srv.URL+medialink.Path+"?t=") {
		t.Fatal(link)
	}
	want(t, "name", sc["name"], "Profil Kebun é.pdf")
	want(t, "mime", sc["mime"], "application/pdf")
	want(t, "bytes", int64Of(t, sc["bytes"]), len(pdfBody))
	want(t, "expires", sc["expiresAt"], time.UnixMilli(NOW).Add(medialink.TTL).UTC().Format(time.RFC3339))

	// A HEAD is no download, so it leaves the link alone.
	if res, _ := fetch(t, http.MethodHead, link); res.StatusCode == http.StatusOK {
		t.Fatal("HEAD is not a download")
	}
	res, body := fetch(t, http.MethodGet, link)
	want(t, "status", res.StatusCode, 200)
	want(t, "body", body, pdfBody)
	want(t, "type", res.Header.Get("content-type"), "application/pdf")
	want(t, "cache", res.Header.Get("cache-control"), "private, no-store")
	disp, params, err := mime.ParseMediaType(res.Header.Get("content-disposition"))
	if err != nil || disp != "attachment" || params["filename"] != "Profil Kebun é.pdf" {
		t.Fatalf("%q %v", res.Header.Get("content-disposition"), err)
	}

	// Used up, and a made-up token reads the same.
	again, used := fetch(t, http.MethodGet, link)
	fake, unknown := fetch(t, http.MethodGet, h.srv.URL+medialink.Path+"?t=made-up")
	want(t, "again", again.StatusCode, 404)
	want(t, "fake", fake.StatusCode, 404)
	want(t, "same words", used, unknown)

	u, err := url.Parse(link)
	if err != nil {
		t.Fatal(err)
	}
	if all := strings.Join(logs, "\n"); strings.Contains(all, u.Query().Get("t")) || !strings.Contains(all, medialink.Path) {
		t.Fatalf("the request log: %s", all)
	}
}

func TestMediaLinkExpires(t *testing.T) {
	now := NOW
	h := newMCPHub(t, nil, func(o *Options) { o.Now = func() int64 { return now } })
	id := storedPDF(t, h, "a.pdf")
	r := callTool(t, h.connect(h.all), "get_media_link", map[string]any{"account": "vorneo", "message_id": id})
	now += medialink.TTL.Milliseconds()
	res, _ := fetch(t, http.MethodGet, r.StructuredContent.(map[string]any)["url"].(string))
	want(t, "status", res.StatusCode, 404)
}

func TestMediaLinkUsesThePublicURLAndNamesANamelessFile(t *testing.T) {
	h := newMCPHub(t, nil, func(o *Options) { o.PublicURL = "https://wa-hub.example.com/" })
	id := storedPDF(t, h, "")
	sc := callTool(t, h.connect(h.all), "get_media_link", map[string]any{"account": "vorneo", "message_id": id}).StructuredContent.(map[string]any)
	if !strings.HasPrefix(sc["url"].(string), "https://wa-hub.example.com/v1/media-link?t=") {
		t.Fatal(sc["url"])
	}
	match(t, "name", `^document-\d+\.pdf$`, sc["name"].(string))
}

func TestMediaLinkNeedsAStoredFile(t *testing.T) {
	h := newMCPHub(t, nil)
	s := h.connect(h.all)
	deferred, _ := h.p.DB.Get(bg, "SELECT message_id FROM media")
	r := callTool(t, s, "get_media_link", map[string]any{"account": "personal", "message_id": db.Int(deferred, "message_id")})
	if !r.IsError {
		t.Fatal("a file not downloaded yet has no link")
	}
	match(t, "asked", "asked for it now", textOf(r))
	st, _ := h.p.DB.Get(bg, "SELECT status FROM media")
	want(t, "pending", db.Str(st, "status"), "pending")
	plain, _ := h.v.DB.Get(bg, "SELECT id FROM messages WHERE type = 'text'")
	r = callTool(t, s, "get_media_link", map[string]any{"account": "vorneo", "message_id": db.Int(plain, "id")})
	if !r.IsError {
		t.Fatal("no attachment, no link")
	}
	match(t, "no attachment", "no attachment", textOf(r))
}
