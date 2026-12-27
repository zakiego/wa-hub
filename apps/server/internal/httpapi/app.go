// Package httpapi is wa-hub's HTTP surface: one handler over every account
// (ADR 0002, 0004). Ported from src/api/app.ts.
//
//	GET  /livez                                  container healthcheck, no database
//	GET  /health, /health/{account}              socket state and freshness, no token
//
//	/v1/...       a wa-hub bearer token (internal/tokens), scoped to accounts
//	/api/v1/changes  the same tokens: the changes feed Recall pulls (changes.go)
//	/mcp          MCP over streamable HTTP, the same tokens (internal/mcpserver)
//	GET /v1/media-link?t=...  one attachment, for whoever holds a link from MCP's
//	              get_media_link: no bearer, one download, 10 minutes (internal/medialink)
//	/app/api/...  the same routes for the dashboard, behind Cloudflare Access
//	/.well-known/oauth-*, /oauth/*, /app/oauth/authorize
//	              OAuth for /mcp when Options.OAuth is set (internal/oauth)
//
//	/app/api/connections, /app/api/keys
//	              who may reach wa-hub (connections.go), dashboard only
//	GET|POST|DELETE /app/api/accounts/{account}/pair  relink a parked account (pair.go), dashboard only
//	POST /app/api/accounts, DELETE /app/api/accounts/{account},
//	GET|PATCH /app/api/accounts/{account}/settings
//	              add, remove and change accounts in hub.db (accounts.go), dashboard only
//
//	GET    /accounts                              the accounts the caller may read
//	GET    /accounts/{account}/chats?tab=&cursor=&limit=&sort=&kind=dm|group&late=1
//	GET    /accounts/{account}/chats/{id}?before=|around=&limit=
//	POST   /accounts/{account}/chats/{id}/state   { state: open|done|snoozed, until? }   triage
//	POST   /accounts/{account}/chats/{id}/notes   { body }                               triage
//	POST   /accounts/{account}/chats/{id}/refs    { system, ref, url? }                  triage
//	DELETE /accounts/{account}/chats/{id}/refs/{ref}                                     triage
//	GET    /accounts/{account}/search?q=
//	GET    /accounts/{account}/stats?days=
//	GET    /accounts/{account}/status
//	GET    /accounts/{account}/media/<key>        one object from the account's bucket
//	POST   /accounts/{account}/media/{id}/fetch   download an on-demand file now (ADR 0005)
//	POST   /accounts/{account}/chats/{id}/messages { body }                              send
//	GET    /accounts/{account}/chats/{id}/outbox  texts on their way out, and just settled
//
// A caller outside an account's list gets 403 with the same body whether the
// account exists or not. Writes need the triage scope and an actor: x-actor
// for a token, the email for an Access identity. The one write that reaches
// WhatsApp is a text (ADR 0009): it needs the send scope, which no token or
// connection has until a person turns it on, and an account whose policy
// allows sending.
//
// Routing is done by hand on the escaped path rather than with
// http.ServeMux, which would clean and redirect a path like
// media/../media/..., where Node answered 404.
package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/zakiego/wa-hub/internal/access"
	"github.com/zakiego/wa-hub/internal/accounts"
	"github.com/zakiego/wa-hub/internal/db"
	"github.com/zakiego/wa-hub/internal/hubdb"
	"github.com/zakiego/wa-hub/internal/jsstr"
	"github.com/zakiego/wa-hub/internal/mcpserver"
	"github.com/zakiego/wa-hub/internal/medialink"
	"github.com/zakiego/wa-hub/internal/oauth"
	"github.com/zakiego/wa-hub/internal/objects"
	"github.com/zakiego/wa-hub/internal/outbox"
	"github.com/zakiego/wa-hub/internal/queries"
	"github.com/zakiego/wa-hub/internal/reader"
	"github.com/zakiego/wa-hub/internal/stats"
	"github.com/zakiego/wa-hub/internal/tokens"
)

// AccountCtx is one account the app serves: its config, its database and
// its bucket.
type AccountCtx struct {
	Account accounts.Account
	DB      db.DB
	// Objects may be nil: media then answers 503.
	Objects objects.Store
}

// Options configures the app.
type Options struct {
	// Accounts are served when Set is nil.
	Accounts []AccountCtx
	// Set is the live account set, which follows hub.db (ADR 0012). Nil: one
	// is made from Accounts. serve passes its own so its loops see the
	// accounts added while it runs.
	Set *AccountSet
	// OpenAccount opens an account's archive and media, as serve does for
	// each account at boot. With Hub it turns on the dashboard's account
	// routes (add, remove, settings); without them those answer 503.
	OpenAccount OpenFunc
	// HasData reports whether an account id still has data on disk from an
	// account removed earlier; an id made from a label skips those. Nil: none.
	HasData func(id string) bool
	// CloseDelay is how long a removed account's database stays open for the
	// requests still reading it. Zero means 30 s.
	CloseDelay time.Duration
	Tokens     tokens.Source
	// Access guards /app/api. Nil turns /app/api off, unless DevIdentity is set.
	Access access.Verifier
	// DevIdentity is dev only: /app/api treats its callers as this email,
	// with no Access. Refused when Access is set.
	DevIdentity string
	// Reader reads documents and voice notes for MCP's get_media; nil serves
	// images and text only.
	Reader reader.Reader
	// Web is the built dashboard (web/dist), served at /app; nil answers
	// 404 there.
	Web fs.FS
	// OAuth, when set, lets MCP clients sign in through the consent page
	// (internal/oauth); its tokens work on /mcp only. Nil keeps /mcp to
	// wa-hub tokens.
	OAuth *oauth.Store
	// PublicURL is the origin OAuth clients reach. Empty: from the request.
	PublicURL string
	// Hub is the app's own database: API keys made in the dashboard. Nil
	// turns those routes off; the token file still works.
	Hub *hubdb.Store
	Now func() int64
	Log func(string)
}

// What a media answer passes on; nothing else goes back.
var mediaHeaders = []string{"content-type", "content-length", "content-range", "etag"}

var (
	systemRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,39}$`)
	httpRe   = regexp.MustCompile(`^https?://`)
	// Dashboard-only routes, matched before the ones /v1 shares.
	manageRe = regexp.MustCompile(`^/app/api/(connections|keys)(/|$)`)
)

type app struct {
	o   Options
	set *AccountSet
	// addMu makes adding and removing accounts one at a time.
	addMu sync.Mutex
	mcp   http.Handler
	// oauth is nil unless Options.OAuth is set.
	oauth *oauth.Server
	// tokens is the token file plus the dashboard's API keys, for /v1.
	tokens tokens.Source
	// mcpTokens is those plus OAuth's, for /mcp.
	mcpTokens tokens.Source
	// links are the download links get_media_link made and nobody used yet.
	links medialink.Store
}

// New builds the handler. It fails when Access and DevIdentity are both set.
func New(o Options) (http.Handler, error) {
	if o.Access != nil && o.DevIdentity != "" {
		return nil, errors.New("devIdentity is for dev only and can't be set with Access")
	}
	if o.Now == nil {
		return nil, errors.New("httpapi: Options.Now is required")
	}
	if o.Log == nil {
		o.Log = func(l string) { log.Println(l) }
	}
	if o.Set == nil {
		o.Set = NewAccountSet(o.Accounts)
	}
	a := &app{o: o, set: o.Set}
	a.mcp = mcpserver.Handler(mcpserver.Options{
		List: a.set.mcpAccounts, Reader: o.Reader, Now: o.Now, Links: &a.links,
		Origin: func(r *http.Request) string { return oauth.Origin(o.PublicURL, r) },
	})
	a.tokens = o.Tokens
	if o.Hub != nil {
		a.tokens = tokens.Multi(o.Tokens, o.Hub)
	}
	a.mcpTokens = a.tokens
	if o.OAuth != nil {
		oo := oauth.Options{Store: o.OAuth, PublicURL: o.PublicURL, List: a.set.oauthAccounts, Identity: a.identity, Now: o.Now, Log: o.Log}
		a.oauth = oauth.New(oo)
		a.mcpTokens = tokens.Multi(a.tokens, a.oauth)
	}
	return a, nil
}

// state is what one request learns on its way through: who it is and who a
// write is for, for the log line.
type state struct {
	principal *tokens.Principal
	actor     string
}

type stateKey struct{}

func stateOf(r *http.Request) *state {
	s, _ := r.Context().Value(stateKey{}).(*state)
	return s
}

// handler answers a request; an error it returns is logged and becomes 500.
type handler func(w http.ResponseWriter, r *http.Request) error

type recorder struct {
	http.ResponseWriter
	status int
}

func (r *recorder) WriteHeader(code int) {
	if r.status == 0 {
		r.status = code
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *recorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.ResponseWriter.Write(b)
}

func (r *recorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

func (r *recorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) error {
	b, err := marshal(v)
	if err != nil {
		return err
	}
	w.Header().Set("content-type", "application/json")
	w.WriteHeader(status)
	_, err = w.Write(b)
	return err
}

type errBody struct {
	Error string `json:"error"`
}

func fail(w http.ResponseWriter, status int, msg string) error {
	return writeJSON(w, status, errBody{msg})
}

func (a *app) now() int64 { return a.o.Now() }

// run calls h, and turns an error or a panic into a logged 500.
func (a *app) run(h handler, w http.ResponseWriter, r *http.Request) {
	rec := &recorder{ResponseWriter: w}
	defer func() {
		if p := recover(); p != nil {
			if p == http.ErrAbortHandler {
				panic(p)
			}
			a.o.Log(fmt.Sprintf("[api] %s %s failed: %v\n%s", r.Method, r.URL.Path, p, debug.Stack()))
			if rec.status == 0 {
				fail(rec, http.StatusInternalServerError, "internal error")
			}
		}
	}()
	if err := h(rec, r); err != nil {
		a.o.Log(fmt.Sprintf("[api] %s %s failed: %v", r.Method, r.URL.Path, err))
		if rec.status == 0 {
			fail(rec, http.StatusInternalServerError, "internal error")
		}
	}
}

// logged writes the [api] line once the request is answered.
func (a *app) logged(next handler) handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		st := &state{}
		r = r.WithContext(context.WithValue(r.Context(), stateKey{}, st))
		rec := &recorder{ResponseWriter: w}
		var err error
		func() {
			defer func() {
				if p := recover(); p != nil {
					if rec.status == 0 {
						rec.status = http.StatusInternalServerError
					}
					a.logLine(r, rec.status, st)
					panic(p)
				}
			}()
			err = next(rec, r)
		}()
		status := rec.status
		if err != nil && status == 0 {
			status = http.StatusInternalServerError
		}
		if status == 0 {
			status = http.StatusOK
		}
		a.logLine(r, status, st)
		return err
	}
}

func (a *app) logLine(r *http.Request, status int, st *state) {
	who := "-"
	if st.principal != nil {
		who = st.principal.Kind + "=" + st.principal.Name
	}
	actor := ""
	if st.actor != "" {
		actor = " actor=" + st.actor
	}
	a.o.Log(fmt.Sprintf("[api] %s %s %d %s%s", r.Method, r.URL.Path, status, who, actor))
}

// bearer checks a wa-hub token from src. For /mcp, src also takes OAuth
// tokens, and a 401 points the client at the OAuth metadata.
func (a *app) bearer(src tokens.Source, oauthChallenge bool, next handler) handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		if src == nil || src.Count() == 0 {
			return fail(w, http.StatusServiceUnavailable, "no wa-hub tokens are configured")
		}
		got := r.Header.Get("authorization")
		if len(got) >= 6 && strings.EqualFold(got[:6], "bearer") {
			rest := got[6:]
			if trimmed := strings.TrimLeftFunc(rest, queries.IsJSSpace); trimmed != rest {
				got = trimmed
			}
		}
		got = queries.TrimJS(got)
		var p *tokens.Principal
		if got != "" {
			p = src.Verify(got)
		}
		if p == nil {
			challenge := `Bearer realm="wa-hub"`
			if oauthChallenge && a.oauth != nil {
				challenge = a.oauth.Challenge(r)
				if got != "" {
					challenge += `, error="invalid_token"`
				}
				w.Header().Set("access-control-expose-headers", "WWW-Authenticate")
			}
			w.Header().Set("www-authenticate", challenge)
			return fail(w, http.StatusUnauthorized, "unauthorized")
		}
		stateOf(r).principal = p
		return next(w, r.WithContext(tokens.WithPrincipal(r.Context(), p)))
	}
}

// identity is the Cloudflare Access email on r, or "" with the status and
// message to answer.
func (a *app) identity(r *http.Request) (string, int, string) {
	var email string
	switch {
	case a.o.Access != nil:
		if jwt := r.Header.Get("cf-access-jwt-assertion"); jwt != "" {
			email, _ = a.o.Access.Verify(r.Context(), jwt)
		}
	case a.o.DevIdentity != "":
		email = a.o.DevIdentity
	default:
		return "", http.StatusServiceUnavailable, "Cloudflare Access is not configured"
	}
	if email == "" {
		return "", http.StatusUnauthorized, "unauthorized"
	}
	return email, 0, ""
}

// accessAuth checks the Cloudflare Access identity for /app/api.
func (a *app) accessAuth(next handler) handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		email, status, msg := a.identity(r)
		if email == "" {
			return fail(w, status, msg)
		}
		// The Access cookie rides along with a request from any page on the
		// same site, so a write must come from the dashboard itself.
		if r.Method != http.MethodGet && r.Method != http.MethodHead && !sameOrigin(r) {
			return fail(w, http.StatusForbidden, "cross-site request")
		}
		p := &tokens.Principal{Kind: "access", Name: email, All: true, Scopes: []string{tokens.ScopeRead, tokens.ScopeTriage, tokens.ScopeSend}}
		stateOf(r).principal = p
		return next(w, r.WithContext(tokens.WithPrincipal(r.Context(), p)))
	}
}

func notFound(w http.ResponseWriter) error {
	w.Header().Set("content-type", "text/plain;charset=UTF-8")
	w.WriteHeader(http.StatusNotFound)
	_, err := io.WriteString(w, "404 Not Found")
	return err
}

// segments splits an escaped path into its unescaped parts. A part with a
// bad escape stays as it came; no route matches it.
func segments(escaped string) []string {
	parts := strings.Split(strings.TrimPrefix(escaped, "/"), "/")
	for i, p := range parts {
		if u, err := url.PathUnescape(p); err == nil {
			parts[i] = u
		}
	}
	return parts
}

func (a *app) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a.run(a.route, w, r)
}

func (a *app) route(w http.ResponseWriter, r *http.Request) error {
	path := r.URL.EscapedPath()
	if a.oauth != nil && (strings.HasPrefix(path, "/.well-known/") || strings.HasPrefix(path, "/oauth/") || path == oauth.AuthorizePath) {
		var handled bool
		err := a.logged(func(w http.ResponseWriter, r *http.Request) error {
			var err error
			handled, err = a.oauth.Route(w, r, path)
			if !handled {
				return notFound(w)
			}
			return err
		})(w, r)
		return err
	}
	switch {
	case path == "/livez" && r.Method == http.MethodGet:
		w.Header().Set("content-type", "text/plain;charset=UTF-8")
		_, err := io.WriteString(w, "ok")
		return err
	case path == "/health" && r.Method == http.MethodGet:
		return a.health(w, r)
	case strings.HasPrefix(path, "/health/") && r.Method == http.MethodGet:
		segs := segments(path)
		if len(segs) != 2 || segs[1] == "" {
			return notFound(w)
		}
		return a.healthOne(w, r, segs[1])
	case path == "/mcp":
		return a.logged(a.bearer(a.mcpTokens, true, func(w http.ResponseWriter, r *http.Request) error {
			a.mcp.ServeHTTP(w, r)
			return nil
		}))(w, r)
	case path == "/api/v1/changes":
		return a.logged(a.bearer(a.tokens, false, a.changes))(w, r)
	case path == medialink.Path && r.Method == http.MethodGet:
		return a.logged(a.mediaLink)(w, r)
	case strings.HasPrefix(path, "/v1/"):
		rest := strings.TrimPrefix(path, "/v1")
		return a.logged(a.bearer(a.tokens, false, func(w http.ResponseWriter, r *http.Request) error { return a.api(w, r, rest) }))(w, r)
	case manageRe.MatchString(path):
		return a.logged(a.accessAuth(func(w http.ResponseWriter, r *http.Request) error {
			return a.manage(w, r, segments(strings.TrimPrefix(path, "/app/api/")))
		}))(w, r)
	case strings.HasPrefix(path, "/app/api/") || path == "/app/api":
		rest := strings.TrimPrefix(path, "/app/api")
		return a.logged(a.accessAuth(func(w http.ResponseWriter, r *http.Request) error { return a.api(w, r, rest) }))(w, r)
	case path == "/app" || strings.HasPrefix(path, "/app/"):
		return a.web(w, r, path)
	case path == "/" && (r.Method == http.MethodGet || r.Method == http.MethodHead):
		http.Redirect(w, r, "/app/", http.StatusFound)
		return nil
	}
	return notFound(w)
}

// healthView is /health's answer for one account: no park reason, since
// /health takes no token.
type healthView struct {
	OK          bool   `json:"ok"`
	Socket      string `json:"socket"`
	Stale       bool   `json:"stale"`
	SocketAt    *int64 `json:"socketAt"`
	HeartbeatAt *int64 `json:"heartbeatAt"`
	LastEventAt *int64 `json:"lastEventAt"`
}

func (a *app) healthOf(ctx context.Context, c *AccountCtx) (healthView, error) {
	h, err := queries.HealthOf(ctx, c.DB, c.Account.ID, a.now())
	if err != nil {
		return healthView{}, err
	}
	return healthView{OK: h.OK, Socket: h.Socket, Stale: h.Stale, SocketAt: h.SocketAt, HeartbeatAt: h.HeartbeatAt, LastEventAt: h.LastEventAt}, nil
}

type healthFail struct {
	OK    bool   `json:"ok"`
	Error string `json:"error"`
}

func (a *app) health(w http.ResponseWriter, r *http.Request) error {
	all := &ordered{}
	ok := true
	for _, c := range a.set.List() {
		h, err := a.healthOf(r.Context(), c)
		if err != nil {
			return writeJSON(w, http.StatusServiceUnavailable, healthFail{false, err.Error()})
		}
		ok = ok && h.OK
		all.set(c.Account.ID, h)
	}
	return writeJSON(w, http.StatusOK, struct {
		OK       bool     `json:"ok"`
		Accounts *ordered `json:"accounts"`
		Now      int64    `json:"now"`
	}{ok, all, a.now()})
}

func (a *app) healthOne(w http.ResponseWriter, r *http.Request, id string) error {
	c := a.set.Get(id)
	if c == nil {
		return fail(w, http.StatusNotFound, "not found")
	}
	h, err := a.healthOf(r.Context(), c)
	if err != nil {
		return writeJSON(w, http.StatusServiceUnavailable, healthFail{false, err.Error()})
	}
	body, err := merge(h, "now", a.now())
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, body)
}

// api routes one request under /v1 or /app/api; rest is the escaped path
// after the prefix.
func (a *app) api(w http.ResponseWriter, r *http.Request, rest string) error {
	segs := segments(rest)
	if len(segs) == 0 || segs[0] != "accounts" {
		return notFound(w)
	}
	p := stateOf(r).principal
	if len(segs) == 1 {
		switch r.Method {
		case http.MethodGet:
			return a.listAccounts(w, r, p)
		case http.MethodPost:
			return a.accountsWrite(w, r, "", false)
		}
		return notFound(w)
	}
	if len(segs) == 2 && segs[1] != "" && r.Method == http.MethodDelete {
		return a.accountsWrite(w, r, segs[1], false)
	}
	if len(segs) == 3 && segs[1] != "" && segs[2] == "settings" && (r.Method == http.MethodGet || r.Method == http.MethodPatch) {
		return a.accountsWrite(w, r, segs[1], true)
	}
	// Every account route: the caller must hold the account, then it must exist.
	id := segs[1]
	if id == "" || !p.CanRead(id) {
		return fail(w, http.StatusForbidden, "forbidden")
	}
	c := a.set.Get(id)
	if c == nil {
		return fail(w, http.StatusNotFound, "not found")
	}
	route := segs[2:]
	m := r.Method
	switch {
	case len(route) == 1 && route[0] == "chats" && m == http.MethodGet:
		return a.listChats(w, r, c)
	case len(route) == 2 && route[0] == "chats" && m == http.MethodGet:
		return a.getChat(w, r, c, route[1])
	case len(route) == 3 && route[0] == "chats" && route[2] == "state" && m == http.MethodPost:
		return a.triage(w, r, c, func(actor string) error { return a.setState(w, r, c, route[1], actor) })
	case len(route) == 3 && route[0] == "chats" && route[2] == "notes" && m == http.MethodPost:
		return a.triage(w, r, c, func(actor string) error { return a.addNote(w, r, c, route[1], actor) })
	case len(route) == 3 && route[0] == "chats" && route[2] == "refs" && m == http.MethodPost:
		return a.triage(w, r, c, func(actor string) error { return a.addRef(w, r, c, route[1], actor) })
	case len(route) == 4 && route[0] == "chats" && route[2] == "refs" && m == http.MethodDelete:
		return a.triage(w, r, c, func(string) error { return a.deleteRef(w, r, c, route[1], route[3]) })
	case len(route) == 3 && route[0] == "chats" && route[2] == "messages" && m == http.MethodPost:
		return a.sending(w, r, c, func(actor string) error { return a.sendText(w, r, c, route[1], actor) })
	case len(route) == 3 && route[0] == "chats" && route[2] == "outbox" && m == http.MethodGet:
		return a.outbox(w, r, c, route[1])
	case len(route) == 1 && route[0] == "search" && m == http.MethodGet:
		return a.search(w, r, c)
	case len(route) == 1 && route[0] == "stats" && m == http.MethodGet:
		return a.stats(w, r, c)
	case len(route) == 1 && route[0] == "status" && m == http.MethodGet:
		return a.status(w, r, c)
	case len(route) == 1 && route[0] == "pair":
		return a.pair(w, r, c)
	case len(route) == 3 && route[0] == "media" && route[2] == "fetch" && m == http.MethodPost:
		return a.fetchMedia(w, r, c, route[1])
	case len(route) >= 2 && route[0] == "media" && m == http.MethodGet:
		return a.media(w, r, c, rest)
	}
	return notFound(w)
}

// triage is a write: the triage scope and someone to attribute it to.
func (a *app) triage(w http.ResponseWriter, r *http.Request, c *AccountCtx, next func(actor string) error) error {
	return a.write(w, r, c, tokens.ScopeTriage, next)
}

// sending is the write that reaches WhatsApp: the account's policy must
// allow it, and the caller must hold the send scope.
func (a *app) sending(w http.ResponseWriter, r *http.Request, c *AccountCtx, next func(actor string) error) error {
	if !c.Account.Policy.Send {
		return fail(w, http.StatusForbidden, "sending is off for this account")
	}
	return a.write(w, r, c, tokens.ScopeSend, next)
}

func (a *app) write(w http.ResponseWriter, r *http.Request, c *AccountCtx, scope string, next func(actor string) error) error {
	st := stateOf(r)
	p := st.principal
	if !p.Can(c.Account.ID, scope) {
		return fail(w, http.StatusForbidden, "forbidden")
	}
	actor := p.Name
	if p.Kind != "access" {
		actor = jsstr.Slice(queries.TrimJS(r.Header.Get("x-actor")), 0, 200)
	}
	if actor == "" {
		return fail(w, http.StatusBadRequest, "x-actor is required for writes")
	}
	st.actor = actor
	return next(actor)
}

// sendText queues one text for the account's ingest to send.
func (a *app) sendText(w http.ResponseWriter, r *http.Request, c *AccountCtx, id, actor string) error {
	ctx := r.Context()
	chat, err := a.chatOf(ctx, c, id)
	if err != nil {
		return err
	}
	if chat == nil {
		return fail(w, http.StatusNotFound, "not found")
	}
	text, _ := body(r)["body"].(string)
	it, err := outbox.Enqueue(ctx, c.DB, c.Account.ID, chat.ID, text, actor, a.now())
	switch {
	case errors.Is(err, outbox.ErrEmpty), errors.Is(err, outbox.ErrTooLong):
		return fail(w, http.StatusBadRequest, fmt.Sprintf("a message is 1 to %d characters", outbox.MaxBody))
	case errors.Is(err, outbox.ErrRate):
		return fail(w, http.StatusTooManyRequests, err.Error())
	case err != nil:
		return err
	}
	a.o.Log(fmt.Sprintf("[send] %s chat %d queued as %d by %s", c.Account.ID, chat.ID, it.ID, actor))
	return writeJSON(w, http.StatusAccepted, struct {
		Message *outbox.Item `json:"message"`
	}{it})
}

func (a *app) outbox(w http.ResponseWriter, r *http.Request, c *AccountCtx, id string) error {
	ctx := r.Context()
	chat, err := a.chatOf(ctx, c, id)
	if err != nil {
		return err
	}
	if chat == nil {
		return fail(w, http.StatusNotFound, "not found")
	}
	// With the account's ingest stopped nobody else ends a text that waited
	// too long, and the dashboard would show it as sending forever.
	if c.Account.Policy.Send {
		if _, err := outbox.Expire(ctx, c.DB, c.Account.ID, a.now()); err != nil {
			return err
		}
		if _, err := outbox.Abandon(ctx, c.DB, c.Account.ID, a.now()); err != nil {
			return err
		}
	}
	items, err := outbox.ForChat(ctx, c.DB, chat.ID, a.now())
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, struct {
		Messages []outbox.Item `json:"messages"`
		Now      int64         `json:"now"`
	}{items, a.now()})
}

type accountView struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Policy struct {
		Timezone string `json:"timezone"`
		Media    string `json:"media"`
		Groups   bool   `json:"groups"`
		// Left out when off, so an account that only reads answers as before.
		Send bool `json:"send,omitempty"`
	} `json:"policy"`
	Scopes []string        `json:"scopes"`
	Health any             `json:"health"`
	Counts *queries.Counts `json:"counts"`
}

func (a *app) listAccounts(w http.ResponseWriter, r *http.Request, p *tokens.Principal) error {
	list := []accountView{}
	for _, c := range a.set.List() {
		if !p.CanRead(c.Account.ID) {
			continue
		}
		list = append(list, a.viewOf(r.Context(), c, p))
	}
	return writeJSON(w, http.StatusOK, struct {
		Accounts []accountView `json:"accounts"`
		Now      int64         `json:"now"`
	}{list, a.now()})
}

func query(r *http.Request, key string) (string, bool) {
	v, ok := r.URL.Query()[key]
	if !ok || len(v) == 0 {
		return "", false
	}
	return v[0], true
}

func (a *app) listChats(w http.ResponseWriter, r *http.Request, c *AccountCtx) error {
	tab, _ := query(r, "tab")
	if tab != "all" && tab != "snoozed" {
		tab = "unanswered"
	}
	limit, hasLimit := query(r, "limit")
	var cursor *string
	if v, ok := query(r, "cursor"); ok {
		cursor = &v
	}
	sort, _ := query(r, "sort")
	kind, _ := query(r, "kind")
	late, _ := query(r, "late")
	t := a.now()
	chats, next, err := queries.ListChats(r.Context(), c.DB, c.Account.ID, queries.ListOptions{
		Tab: tab, Now: t, Limit: clampInt(orDefault(limit, hasLimit, 50), 1, 100), Cursor: cursor,
		Sort: sort, Kind: kind, Late: late == "1",
	})
	if err != nil {
		return err
	}
	n, err := queries.CountsOf(r.Context(), c.DB, c.Account.ID, t)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, struct {
		Chats      []queries.ChatItem `json:"chats"`
		NextCursor *string            `json:"nextCursor"`
		Counts     queries.Counts     `json:"counts"`
		Now        int64              `json:"now"`
	}{chats, next, n, t})
}

func (a *app) chatOf(ctx context.Context, c *AccountCtx, id string) (*queries.ChatItem, error) {
	n, ok := idParam(id)
	if !ok {
		return nil, nil
	}
	return queries.GetChat(ctx, c.DB, c.Account.ID, n)
}

func (a *app) getChat(w http.ResponseWriter, r *http.Request, c *AccountCtx, id string) error {
	ctx := r.Context()
	chat, err := a.chatOf(ctx, c, id)
	if err != nil {
		return err
	}
	if chat == nil {
		return fail(w, http.StatusNotFound, "not found")
	}
	before, hasBefore := query(r, "before")
	around, hasAround := query(r, "around")
	limit, hasLimit := query(r, "limit")
	page, err := queries.ChatMessages(ctx, c.DB, chat.ID, queries.PageOptions{
		Before: optionalID(before, hasBefore),
		Around: optionalID(around, hasAround),
		Limit:  clampInt(orDefault(limit, hasLimit, queries.PageSize), 1, 200),
	})
	if err != nil {
		return err
	}
	events, err := queries.ChatEvents(ctx, c.DB, chat.ID)
	if err != nil {
		return err
	}
	refs, err := queries.ExternalRefs(ctx, c.DB, chat.ID)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, struct {
		Chat     *queries.ChatItem     `json:"chat"`
		Messages []queries.MessageItem `json:"messages"`
		HasOlder bool                  `json:"hasOlder"`
		HasNewer bool                  `json:"hasNewer"`
		Events   []queries.Event       `json:"events"`
		Refs     []queries.Ref         `json:"refs"`
		Now      int64                 `json:"now"`
	}{chat, page.Messages, page.HasOlder, page.HasNewer, events, refs, a.now()})
}

// body is the request's JSON object; anything that isn't one is empty, never
// a 400 of its own.
func body(r *http.Request) map[string]any {
	b, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		return map[string]any{}
	}
	var v any
	if json.Unmarshal(b, &v) != nil {
		return map[string]any{}
	}
	m, _ := v.(map[string]any)
	if m == nil {
		return map[string]any{}
	}
	return m
}

// field is `body?.key ?? ""` then String() and trim.
func textField(m map[string]any, key string) string {
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	return queries.TrimJS(jsString(v))
}

func (a *app) setState(w http.ResponseWriter, r *http.Request, c *AccountCtx, id, actor string) error {
	ctx := r.Context()
	chat, err := a.chatOf(ctx, c, id)
	if err != nil {
		return err
	}
	if chat == nil {
		return fail(w, http.StatusNotFound, "not found")
	}
	m := body(r)
	s, _ := m["state"].(string)
	t := a.now()
	if s != "open" && s != "done" && s != "snoozed" {
		return fail(w, http.StatusBadRequest, "state must be open, done or snoozed")
	}
	var until any
	var untilJSON any
	if s == "snoozed" {
		raw, present := m["until"]
		u, ok := jsNumberOf(raw, !present)
		if !ok || u == 0 || u <= float64(t) || u > float64(t+90*86_400_000) {
			return fail(w, http.StatusBadRequest, "until must be a future time within 90 days")
		}
		until = numArg(u)
		untilJSON = json.RawMessage(jsNumberText(u))
	}
	ev, err := marshal(&ordered{keys: []string{"from", "to", "until"}, vals: map[string]any{"from": chat.State, "to": s, "until": untilJSON}})
	if err != nil {
		return err
	}
	err = c.DB.Tx(ctx, func(q db.Sql) error {
		if _, err := q.Run(ctx, "UPDATE chats SET state = ?, state_at = ?, snoozed_until = ? WHERE id = ?", s, t, until, chat.ID); err != nil {
			return err
		}
		_, err := q.Run(ctx, "INSERT INTO chat_events (chat_id, kind, body, actor, created_at) VALUES (?, 'state', ?, ?, ?)", chat.ID, string(ev), actor, t)
		return err
	})
	if err != nil {
		return err
	}
	after, err := queries.GetChat(ctx, c.DB, c.Account.ID, chat.ID)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, struct {
		Chat *queries.ChatItem `json:"chat"`
	}{after})
}

func (a *app) addNote(w http.ResponseWriter, r *http.Request, c *AccountCtx, id, actor string) error {
	ctx := r.Context()
	chat, err := a.chatOf(ctx, c, id)
	if err != nil {
		return err
	}
	if chat == nil {
		return fail(w, http.StatusNotFound, "not found")
	}
	text := textField(body(r), "body")
	if text == "" || jsstr.Len(text) > 4000 {
		return fail(w, http.StatusBadRequest, "a note is 1 to 4000 characters")
	}
	if _, err := c.DB.Run(ctx, "INSERT INTO chat_events (chat_id, kind, body, actor, created_at) VALUES (?, 'note', ?, ?, ?)", chat.ID, text, actor, a.now()); err != nil {
		return err
	}
	events, err := queries.ChatEvents(ctx, c.DB, chat.ID)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, struct {
		Events []queries.Event `json:"events"`
	}{events})
}

func (a *app) writeRefs(w http.ResponseWriter, ctx context.Context, c *AccountCtx, chatID int64) error {
	refs, err := queries.ExternalRefs(ctx, c.DB, chatID)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, struct {
		Refs []queries.Ref `json:"refs"`
	}{refs})
}

func (a *app) addRef(w http.ResponseWriter, r *http.Request, c *AccountCtx, id, actor string) error {
	ctx := r.Context()
	chat, err := a.chatOf(ctx, c, id)
	if err != nil {
		return err
	}
	if chat == nil {
		return fail(w, http.StatusNotFound, "not found")
	}
	m := body(r)
	system := textField(m, "system")
	ref := textField(m, "ref")
	var u *string
	if v, ok := m["url"]; ok && v != nil && v != "" {
		s := jsString(v)
		u = &s
	}
	if !systemRe.MatchString(system) {
		return fail(w, http.StatusBadRequest, "system is 1 to 40 lowercase letters, digits, - or _")
	}
	if ref == "" || jsstr.Len(ref) > 200 {
		return fail(w, http.StatusBadRequest, "ref is 1 to 200 characters")
	}
	if u != nil && (jsstr.Len(*u) > 2000 || !httpRe.MatchString(*u)) {
		return fail(w, http.StatusBadRequest, "url must be http(s), up to 2000 characters")
	}
	var urlArg any
	if u != nil {
		urlArg = *u
	}
	if _, err := c.DB.Run(ctx, `INSERT INTO external_refs (chat_id, system, ref, url, actor, created_at) VALUES (?, ?, ?, ?, ?, ?)
       ON CONFLICT (chat_id, system, ref) DO UPDATE SET url = excluded.url`, chat.ID, system, ref, urlArg, actor, a.now()); err != nil {
		return err
	}
	return a.writeRefs(w, ctx, c, chat.ID)
}

func (a *app) deleteRef(w http.ResponseWriter, r *http.Request, c *AccountCtx, id, refID string) error {
	ctx := r.Context()
	chat, err := a.chatOf(ctx, c, id)
	if err != nil {
		return err
	}
	if chat == nil {
		return fail(w, http.StatusNotFound, "not found")
	}
	n, ok := num(refID)
	if !ok {
		return fail(w, http.StatusNotFound, "not found")
	}
	res, err := c.DB.Run(ctx, "DELETE FROM external_refs WHERE id = ? AND chat_id = ?", numArg(n), chat.ID)
	if err != nil {
		return err
	}
	if res.Changes == 0 {
		return fail(w, http.StatusNotFound, "not found")
	}
	return a.writeRefs(w, ctx, c, chat.ID)
}

func (a *app) search(w http.ResponseWriter, r *http.Request, c *AccountCtx) error {
	q, _ := query(r, "q")
	q = jsstr.Slice(q, 0, 200)
	res, err := queries.Search(r.Context(), c.DB, c.Account.ID, q, 50)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, struct {
		Q        string             `json:"q"`
		Chats    []queries.ChatItem `json:"chats"`
		Messages []queries.Hit      `json:"messages"`
	}{q, res.Chats, res.Messages})
}

func (a *app) stats(w http.ResponseWriter, r *http.Request, c *AccountCtx) error {
	days, hasDays := query(r, "days")
	p := c.Account.Policy
	res, err := stats.Stats(r.Context(), c.DB, c.Account.ID, stats.Options{
		Days: orDefault(days, hasDays, 30), Now: a.now(), Timezone: p.Timezone, Open: p.BusinessHours.Open, Close: p.BusinessHours.Close,
	})
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, res)
}

func (a *app) status(w http.ResponseWriter, r *http.Request, c *AccountCtx) error {
	st, err := queries.StatusOf(r.Context(), c.DB, c.Account.ID, a.now())
	if err != nil {
		return err
	}
	body, err := merge(st, "policy", c.Account.Policy)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, body)
}

func (a *app) fetchMedia(w http.ResponseWriter, r *http.Request, c *AccountCtx, id string) error {
	n, ok := idParam(id)
	if !ok {
		return fail(w, http.StatusNotFound, "not found")
	}
	status, found, err := queries.RequestMedia(r.Context(), c.DB, n)
	if err != nil {
		return err
	}
	if !found {
		return fail(w, http.StatusNotFound, "not found")
	}
	return writeJSON(w, http.StatusOK, struct {
		ID     int64  `json:"id"`
		Status string `json:"status"`
	}{n, status})
}

// media serves one object from the account's bucket. The key comes from the
// escaped path after /media/, unescaped once.
func (a *app) media(w http.ResponseWriter, r *http.Request, c *AccountCtx, rest string) error {
	i := strings.Index(rest, "/media/")
	if i < 0 {
		return fail(w, http.StatusNotFound, "not found")
	}
	// rest is /accounts/<id>/media/<key>; the account id can't hold "/media/".
	key, err := url.PathUnescape(rest[i+len("/media/"):])
	if err != nil {
		return fail(w, http.StatusNotFound, "not found")
	}
	// A key names its account (media/<account>/..., avatars/<account>/...);
	// another account's key is a 404 even before the bucket is asked.
	parts := strings.Split(key, "/")
	if !objects.KeyRe.MatchString(key) || len(parts) < 2 || parts[1] != c.Account.ID {
		return fail(w, http.StatusNotFound, "not found")
	}
	if c.Objects == nil {
		return fail(w, http.StatusServiceUnavailable, "the object store is not configured")
	}
	res, err := c.Objects.Get(r.Context(), key, objects.GetOptions{Range: r.Header.Get("range"), IfNoneMatch: r.Header.Get("if-none-match")})
	if err != nil {
		return err
	}
	defer res.Body.Close()
	switch res.Status {
	case 200, 206, 304, 404, 416:
	default:
		// The store's own error (a bad token, Lumbung down) stays in this log.
		b, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
		a.o.Log(fmt.Sprintf("[api] media %s %s: store answered %d %s", c.Account.ID, key, res.Status, jsstr.Slice(string(b), 0, 200)))
		return fail(w, http.StatusBadGateway, "the object store failed")
	}
	for _, h := range mediaHeaders {
		if v := res.Header.Get(h); v != "" {
			w.Header().Set(h, v)
		}
	}
	// Media is private: never in a shared cache.
	w.Header().Set("cache-control", "private, max-age=86400")
	w.WriteHeader(res.Status)
	if res.Status == 200 || res.Status == 206 {
		_, err = io.Copy(w, res.Body)
		if err != nil {
			// The client went away mid-stream; the status is already sent.
			return nil
		}
	}
	return nil
}

// mediaLink serves the attachment behind a link get_media_link made. The
// token is the whole credential, so every refusal reads the same, and it is
// used up before the bucket is asked: a second try needs a new link.
func (a *app) mediaLink(w http.ResponseWriter, r *http.Request) error {
	h := w.Header()
	h.Set("cache-control", "private, no-store")
	h.Set("referrer-policy", "no-referrer")
	h.Set("x-content-type-options", "nosniff")
	h.Set("x-robots-tag", "noindex")
	token, _ := query(r, "t")
	l, ok := a.links.Take(token, a.now())
	if !ok {
		return fail(w, http.StatusNotFound, "this link is used, expired or unknown")
	}
	// An account removed since takes its links with it.
	c := a.set.Get(l.Account)
	if c == nil || c.Objects == nil {
		return fail(w, http.StatusNotFound, "this link is used, expired or unknown")
	}
	res, err := c.Objects.Get(r.Context(), l.Key, objects.GetOptions{})
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.Status != http.StatusOK {
		a.o.Log(fmt.Sprintf("[api] media link %s %s: store answered %d", l.Account, l.Key, res.Status))
		return fail(w, http.StatusBadGateway, "the object store failed")
	}
	if v := res.Header.Get("content-length"); v != "" {
		h.Set("content-length", v)
	}
	// Always a download: a page or an SVG someone sent must not run here.
	h.Set("content-type", l.Mime)
	h.Set("content-security-policy", "sandbox")
	h.Set("content-disposition", mime.FormatMediaType("attachment", map[string]string{"filename": l.Name}))
	w.WriteHeader(http.StatusOK)
	// The status is out: a client that leaves mid-stream is not our error.
	io.Copy(w, res.Body)
	return nil
}
