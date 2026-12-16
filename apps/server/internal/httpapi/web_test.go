package httpapi

import (
	"net/http"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/zakiego/wa-hub/internal/accounts"
	"github.com/zakiego/wa-hub/internal/tokens"
	w "github.com/zakiego/wa-hub/internal/watest"
)

const indexHTML = `<!doctype html><html><body><div id="root"></div><script type="module" src="/app/assets/index-abc123.js"></script></body></html>`

func webApp(t *testing.T, built bool) http.Handler {
	t.Helper()
	o := Options{
		Accounts: []AccountCtx{{Account: accounts.Of("vorneo", nil), DB: w.FreshDB(t, "vorneo")}},
		Tokens:   tokens.Memory(nil),
		Now:      func() int64 { return NOW },
		Log:      func(string) {},
	}
	if built {
		o.Web = fstest.MapFS{
			"index.html":              {Data: []byte(indexHTML)},
			"favicon.svg":             {Data: []byte("<svg/>")},
			"assets/index-abc123.js":  {Data: []byte("console.log(1)")},
			"assets/index-abc123.css": {Data: []byte("body{}")},
		}
	}
	h, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestDashboardServesFilesWithCacheHeaders(t *testing.T) {
	h := webApp(t, true)
	js := serve(h, "GET", "/app/assets/index-abc123.js", nil, "")
	want(t, "js", js.status, 200)
	want(t, "js body", string(js.raw), "console.log(1)")
	want(t, "js cache", js.header.Get("cache-control"), immutable)
	if !strings.Contains(js.header.Get("content-type"), "javascript") {
		t.Fatalf("type %q", js.header.Get("content-type"))
	}
	css := serve(h, "GET", "/app/assets/index-abc123.css", nil, "")
	if !strings.HasPrefix(css.header.Get("content-type"), "text/css") {
		t.Fatalf("css type %q", css.header.Get("content-type"))
	}
	index := serve(h, "GET", "/app/", nil, "")
	want(t, "index", index.status, 200)
	want(t, "index cache", index.header.Get("cache-control"), noCache)
	want(t, "root div", strings.Count(string(index.raw), `<div id="root">`), 1)
	fav := serve(h, "GET", "/app/favicon.svg", nil, "")
	want(t, "favicon", fav.status, 200)
}

func TestDashboardClientRouteFallsBackToIndex(t *testing.T) {
	h := webApp(t, true)
	for _, path := range []string{"/app/chats/12", "/app/accounts/vorneo/stats", "/app/assets", "/app/../etc/passwd"} {
		r := serve(h, "GET", path, nil, "")
		if r.status != 200 || string(r.raw) != indexHTML || r.header.Get("cache-control") != noCache {
			t.Errorf("%s: %d %q", path, r.status, r.header.Get("cache-control"))
		}
	}
	want(t, "missing asset", serve(h, "GET", "/app/assets/gone-123.js", nil, "").status, 404)
	r := serve(h, "GET", "/app", nil, "")
	want(t, "/app redirect", r.status, 308)
	want(t, "/app location", r.header.Get("location"), "/app/")
	r = serve(h, "GET", "/", nil, "")
	want(t, "/ redirect", r.status, 302)
	want(t, "/ location", r.header.Get("location"), "/app/")
}

func TestDashboardNeverShadowsTheAPI(t *testing.T) {
	h := webApp(t, true)
	// No Access and no dev identity: /app/api answers from the API, not the page.
	r := serve(h, "GET", "/app/api/accounts", nil, "")
	want(t, "api", r.status, 503)
	want(t, "api body", r.body["error"], "Cloudflare Access is not configured")
	want(t, "api root", serve(h, "GET", "/app/api", nil, "").status, 503)

	dev, _ := New(Options{
		Accounts: []AccountCtx{{Account: accounts.Of("vorneo", nil), DB: w.FreshDB(t, "vorneo")}},
		Tokens:   tokens.Memory(nil), DevIdentity: "dev@example.com",
		Web: fstest.MapFS{"index.html": {Data: []byte(indexHTML)}},
		Now: func() int64 { return NOW }, Log: func(string) {},
	})
	want(t, "dev api", serve(dev, "GET", "/app/api/accounts", nil, "").status, 200)
	want(t, "unknown api route is not the page", serve(dev, "GET", "/app/api/nope", nil, "").status, 404)
	// The bearer API's 401 still holds next to the files.
	want(t, "v1", serve(h, "GET", "/v1/accounts", nil, "").status, 503)
}

func TestDashboardNotBuilt(t *testing.T) {
	h := webApp(t, false)
	for _, path := range []string{"/app/", "/app/chats/1", "/app"} {
		r := serve(h, "GET", path, nil, "")
		if r.status != 404 || r.body["error"] != "the dashboard is not built" {
			t.Errorf("%s: %d %s", path, r.status, r.raw)
		}
	}
}
