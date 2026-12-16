package httpapi

import (
	"bytes"
	"errors"
	"io/fs"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// The dashboard's files (apps/app/dist, built by `pnpm --filter @wa-hub/app build` with base /app/).
// They need no auth of their own: Cloudflare Access guards /app at the edge,
// and every byte of data comes from /app/api, which checks Access itself.
//
//	GET /app            308 to /app/
//	GET /app/<file>     the file; assets/ are hashed, so cached for good
//	GET /app/<route>    index.html, for the client router (apps/app/src/lib/router.ts)
//	GET /               302 to /app/

const (
	immutable = "public, max-age=31536000, immutable"
	noCache   = "no-cache"
)

func (a *app) web(w http.ResponseWriter, r *http.Request, escaped string) error {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return notFound(w)
	}
	if a.o.Web == nil {
		return fail(w, http.StatusNotFound, "the dashboard is not built")
	}
	if escaped == "/app" {
		http.Redirect(w, r, "/app/", http.StatusPermanentRedirect)
		return nil
	}
	name, err := url.PathUnescape(strings.TrimPrefix(escaped, "/app/"))
	if err != nil {
		return notFound(w)
	}
	if name != "" && fs.ValidPath(name) {
		b, err := fs.ReadFile(a.o.Web, name)
		if err == nil {
			cache := ""
			switch {
			case strings.HasPrefix(name, "assets/"):
				cache = immutable
			case name == "index.html":
				cache = noCache
			}
			return serveFile(w, r, name, b, cache)
		}
		if !errors.Is(err, fs.ErrNotExist) && !isDir(a.o.Web, name) {
			return err
		}
	}
	// A missing asset is a 404, not the page: a script tag must never get HTML.
	if strings.HasPrefix(name, "assets/") {
		return notFound(w)
	}
	b, err := fs.ReadFile(a.o.Web, "index.html")
	if err != nil {
		return err
	}
	return serveFile(w, r, "index.html", b, noCache)
}

func isDir(fsys fs.FS, name string) bool {
	st, err := fs.Stat(fsys, name)
	return err == nil && st.IsDir()
}

func serveFile(w http.ResponseWriter, r *http.Request, name string, b []byte, cache string) error {
	if cache != "" {
		w.Header().Set("cache-control", cache)
	}
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(b))
	return nil
}
