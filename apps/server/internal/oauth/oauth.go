// Package oauth makes wa-hub an OAuth 2.1 authorization server for its own
// /mcp, so claude.ai (and any MCP client that speaks the MCP auth spec) can
// add it as a connector with only a URL. ADR 0008.
//
//	GET  /.well-known/oauth-protected-resource[/mcp]   RFC 9728
//	GET  /.well-known/oauth-authorization-server       RFC 8414
//	POST /oauth/register                               RFC 7591, open
//	GET  /app/oauth/authorize                          consent page, behind Cloudflare Access
//	POST /app/oauth/authorize                          Allow or Cancel
//	POST /oauth/token                                  authorization_code (PKCE S256), refresh_token
//	POST /oauth/revoke                                 RFC 7009
//
// The consent page sits under /app so Cloudflare Access signs the person in;
// the handler checks the Access identity again. A grant reads the accounts
// picked on the page, read scope only, and its tokens work on /mcp alone.
package oauth

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/zakiego/wa-hub/internal/tokens"
)

const (
	accessTTL  = int64(time.Hour / time.Millisecond)
	refreshTTL = int64(30 * 24 * time.Hour / time.Millisecond)
	codeTTL    = int64(5 * time.Minute / time.Millisecond)
	// reuseGrace keeps a grant alive when two refreshes race with one token;
	// a rotated-out refresh token seen after that ends the grant.
	reuseGrace = int64(30 * time.Second / time.Millisecond)
	consentTTL = int64(10 * time.Minute / time.Millisecond)
	maxClients = 500

	accessPrefix  = "wao_at_"
	refreshPrefix = "wao_rt_"
	codePrefix    = "wao_ac_"
	secretPrefix  = "wao_cs_"

	// AuthorizePath is the consent page.
	AuthorizePath = "/app/oauth/authorize"
)

// Account is one account the consent page offers.
type Account struct {
	ID    string
	Label string
}

// Options configures the server.
type Options struct {
	Store *Store
	// PublicURL is the origin clients reach, like https://wa-hub.zakiego.com.
	// Empty: taken from each request (Host, X-Forwarded-Proto), for dev.
	PublicURL string
	Accounts  []Account
	// List, when set, is read for each consent instead of Accounts, so
	// accounts added from the dashboard are offered without a restart.
	List func() []Account
	// Identity is the signed-in person on the consent page: an email, or ""
	// with the status and message to answer.
	Identity func(r *http.Request) (email string, status int, msg string)
	Now      func() int64
	Log      func(string)
}

// Server answers the OAuth routes and verifies the tokens it issued.
type Server struct{ o Options }

// New builds the server.
func New(o Options) *Server {
	o.PublicURL = strings.TrimRight(o.PublicURL, "/")
	if o.Log == nil {
		o.Log = func(string) {}
	}
	return &Server{o: o}
}

func (s *Server) accounts() []Account {
	if s.o.List != nil {
		return s.o.List()
	}
	return s.o.Accounts
}

// Base is the origin clients see.
func (s *Server) Base(r *http.Request) string { return Origin(s.o.PublicURL, r) }

// Origin is publicURL, or the origin r came in on when that is empty.
func Origin(publicURL string, r *http.Request) string {
	if publicURL != "" {
		return strings.TrimRight(publicURL, "/")
	}
	proto := "http"
	if r.TLS != nil {
		proto = "https"
	}
	if p := r.Header.Get("x-forwarded-proto"); p == "https" || p == "http" {
		proto = p
	}
	return proto + "://" + r.Host
}

// Resource is the protected resource, /mcp.
func (s *Server) Resource(r *http.Request) string { return s.Base(r) + "/mcp" }

// Challenge is the WWW-Authenticate value /mcp sends with a 401.
func (s *Server) Challenge(r *http.Request) string {
	return fmt.Sprintf(`Bearer realm="wa-hub", resource_metadata="%s/.well-known/oauth-protected-resource/mcp"`, s.Base(r))
}

// Route answers path if it's an OAuth route, and reports whether it was.
func (s *Server) Route(w http.ResponseWriter, r *http.Request, path string) (bool, error) {
	switch path {
	case "/.well-known/oauth-protected-resource", "/.well-known/oauth-protected-resource/mcp":
		return true, s.get(w, r, s.protectedResource)
	case "/.well-known/oauth-authorization-server":
		return true, s.get(w, r, s.authServer)
	case "/oauth/register":
		return true, s.post(w, r, s.register)
	case "/oauth/token":
		return true, s.post(w, r, s.token)
	case "/oauth/revoke":
		return true, s.post(w, r, s.revoke)
	case AuthorizePath:
		switch r.Method {
		case http.MethodGet, http.MethodHead:
			return true, s.authorize(w, r)
		case http.MethodPost:
			return true, s.decide(w, r)
		}
		w.Header().Set("allow", "GET, POST")
		return true, oauthError(w, http.StatusMethodNotAllowed, "invalid_request", "method not allowed")
	}
	return false, nil
}

// cors lets a browser-based MCP client read the metadata and call
// register, token and revoke. They carry no cookies.
func cors(w http.ResponseWriter) {
	h := w.Header()
	h.Set("access-control-allow-origin", "*")
	h.Set("access-control-allow-methods", "GET, POST, OPTIONS")
	h.Set("access-control-allow-headers", "authorization, content-type, mcp-protocol-version")
	h.Set("access-control-max-age", "86400")
}

func (s *Server) get(w http.ResponseWriter, r *http.Request, h func(http.ResponseWriter, *http.Request) error) error {
	cors(w)
	switch r.Method {
	case http.MethodOptions:
		w.WriteHeader(http.StatusNoContent)
		return nil
	case http.MethodGet, http.MethodHead:
		return h(w, r)
	}
	return oauthError(w, http.StatusMethodNotAllowed, "invalid_request", "method not allowed")
}

func (s *Server) post(w http.ResponseWriter, r *http.Request, h func(http.ResponseWriter, *http.Request) error) error {
	cors(w)
	switch r.Method {
	case http.MethodOptions:
		w.WriteHeader(http.StatusNoContent)
		return nil
	case http.MethodPost:
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		return h(w, r)
	}
	return oauthError(w, http.StatusMethodNotAllowed, "invalid_request", "method not allowed")
}

func writeJSON(w http.ResponseWriter, status int, v any) error {
	w.Header().Set("content-type", "application/json")
	w.Header().Set("cache-control", "no-store")
	w.WriteHeader(status)
	return json.NewEncoder(w).Encode(v)
}

func oauthError(w http.ResponseWriter, status int, code, desc string) error {
	return writeJSON(w, status, map[string]string{"error": code, "error_description": desc})
}

func (s *Server) protectedResource(w http.ResponseWriter, r *http.Request) error {
	return writeJSON(w, http.StatusOK, map[string]any{
		"resource":                 s.Resource(r),
		"resource_name":            "wa-hub",
		"authorization_servers":    []string{s.Base(r)},
		"scopes_supported":         []string{tokens.ScopeRead},
		"bearer_methods_supported": []string{"header"},
	})
}

func (s *Server) authServer(w http.ResponseWriter, r *http.Request) error {
	b := s.Base(r)
	return writeJSON(w, http.StatusOK, map[string]any{
		"issuer":                                         b,
		"authorization_endpoint":                         b + AuthorizePath,
		"token_endpoint":                                 b + "/oauth/token",
		"registration_endpoint":                          b + "/oauth/register",
		"revocation_endpoint":                            b + "/oauth/revoke",
		"response_types_supported":                       []string{"code"},
		"grant_types_supported":                          []string{"authorization_code", "refresh_token"},
		"code_challenge_methods_supported":               []string{"S256"},
		"token_endpoint_auth_methods_supported":          []string{"none", "client_secret_post", "client_secret_basic"},
		"revocation_endpoint_auth_methods_supported":     []string{"none", "client_secret_post", "client_secret_basic"},
		"scopes_supported":                               []string{tokens.ScopeRead},
		"authorization_response_iss_parameter_supported": true,
	})
}

// --- registration ---

type registration struct {
	RedirectURIs []string `json:"redirect_uris"`
	ClientName   string   `json:"client_name"`
	AuthMethod   string   `json:"token_endpoint_auth_method"`
	GrantTypes   []string `json:"grant_types"`
}

// redirectOK takes https anywhere, http only on loopback, and a custom
// scheme for native apps (cursor://, vscode://). Never a fragment.
func redirectOK(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Fragment != "" || strings.Contains(raw, "#") {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return u.Host != ""
	case "http":
		h := u.Hostname()
		return h == "localhost" || h == "127.0.0.1" || h == "::1"
	case "javascript", "data", "file", "vbscript", "blob", "about":
		return false
	}
	return true
}

func (s *Server) register(w http.ResponseWriter, r *http.Request) error {
	var req registration
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		return oauthError(w, http.StatusBadRequest, "invalid_client_metadata", "body must be JSON")
	}
	if len(req.RedirectURIs) == 0 || len(req.RedirectURIs) > 10 {
		return oauthError(w, http.StatusBadRequest, "invalid_redirect_uri", "redirect_uris needs 1 to 10 entries")
	}
	for _, u := range req.RedirectURIs {
		if len(u) > 2000 || !redirectOK(u) {
			return oauthError(w, http.StatusBadRequest, "invalid_redirect_uri", "redirect_uri must be https, http on loopback, or an app scheme")
		}
	}
	for _, g := range req.GrantTypes {
		if g != "authorization_code" && g != "refresh_token" {
			return oauthError(w, http.StatusBadRequest, "invalid_client_metadata", "unsupported grant type "+g)
		}
	}
	method := req.AuthMethod
	switch method {
	case "":
		method = "none"
	case "none", "client_secret_post", "client_secret_basic":
	default:
		return oauthError(w, http.StatusBadRequest, "invalid_client_metadata", "unsupported token_endpoint_auth_method")
	}
	name := strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			return -1
		}
		return r
	}, req.ClientName))
	if name == "" {
		name = "MCP client"
	}
	if r := []rune(name); len(r) > 80 {
		name = string(r[:80])
	}
	ctx := r.Context()
	now := s.o.Now()
	if err := s.o.Store.prune(ctx, now); err != nil {
		return err
	}
	if room, err := s.o.Store.makeRoom(ctx, maxClients); err != nil {
		return err
	} else if !room {
		return oauthError(w, http.StatusServiceUnavailable, "temporarily_unavailable", "too many clients hold grants")
	}
	c := Client{ID: "waoc_" + randomID(), Name: name, RedirectURIs: req.RedirectURIs, AuthMethod: method, CreatedAt: now}
	var sec string
	if method != "none" {
		sec = secretPrefix + secret(32)
		c.SecretHash = hash(sec)
	}
	if err := s.o.Store.addClient(ctx, c); err != nil {
		return err
	}
	s.o.Log(fmt.Sprintf("[oauth] registered %s %q", c.ID, c.Name))
	out := map[string]any{
		"client_id":                  c.ID,
		"client_id_issued_at":        now / 1000,
		"client_name":                c.Name,
		"redirect_uris":              c.RedirectURIs,
		"token_endpoint_auth_method": method,
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
		"scope":                      tokens.ScopeRead,
	}
	if sec != "" {
		out["client_secret"] = sec
		out["client_secret_expires_at"] = 0
	}
	return writeJSON(w, http.StatusCreated, out)
}

// --- authorize ---

// redirectWith sends the browser back to the client with params.
func redirectWith(w http.ResponseWriter, r *http.Request, to string, params url.Values, status int) error {
	u, err := url.Parse(to)
	if err != nil {
		return err
	}
	q := u.Query()
	for k, v := range params {
		q[k] = v
	}
	u.RawQuery = q.Encode()
	http.Redirect(w, r, u.String(), status)
	return nil
}

func (s *Server) authorize(w http.ResponseWriter, r *http.Request) error {
	email, status, _ := s.o.Identity(r)
	if email == "" {
		return s.page(w, status, identityPage(status))
	}
	q := r.URL.Query()
	ctx := r.Context()
	c, err := s.o.Store.client(ctx, q.Get("client_id"))
	if errors.Is(err, errNotFound) {
		return s.page(w, http.StatusBadRequest, pageData{Error: "Aplikasi ini belum terdaftar. Hubungkan ulang dari aplikasinya."})
	}
	if err != nil {
		return err
	}
	redirect := q.Get("redirect_uri")
	if redirect == "" && len(c.RedirectURIs) == 1 {
		redirect = c.RedirectURIs[0]
	}
	if !slices.Contains(c.RedirectURIs, redirect) {
		return s.page(w, http.StatusBadRequest, pageData{Error: again("Alamat balik aplikasi ini tidak cocok.")})
	}
	// A bad request shows the page instead of bouncing back: a redirect on
	// error would make this an open redirector for any registered URI.
	challenge := q.Get("code_challenge")
	switch {
	case q.Get("response_type") != "code":
		return s.page(w, http.StatusBadRequest, pageData{Error: again("Aplikasi meminta jenis izin yang tidak didukung.")})
	case q.Get("code_challenge_method") != "S256" || len(challenge) < 43 || len(challenge) > 128:
		return s.page(w, http.StatusBadRequest, pageData{Error: again("Aplikasi tidak mengirim PKCE S256.")})
	case q.Get("resource") != "" && strings.TrimRight(q.Get("resource"), "/") != s.Resource(r):
		return s.page(w, http.StatusBadRequest, pageData{Error: again("Aplikasi meminta server lain.")})
	}
	p := pending{ID: secret(24), ClientID: c.ID, RedirectURI: redirect, State: q.Get("state"), CodeChallenge: challenge, Email: email, ExpiresAt: s.o.Now() + consentTTL}
	if err := s.o.Store.addPending(ctx, p); err != nil {
		return err
	}
	return s.page(w, http.StatusOK, s.consentData(c, p, email, nil, ""))
}

func again(msg string) string { return msg + " Hubungkan ulang dari aplikasinya." }

// knownHosts are where a code may go without a warning on the page.
var knownHosts = []string{"claude.ai", "claude.com"}

func (s *Server) consentData(c *Client, p pending, email string, picked []string, errMsg string) pageData {
	d := pageData{Client: c.Name, Host: hostOf(p.RedirectURI), Email: email, Request: p.ID, Error: errMsg, Unknown: !knownRedirect(p.RedirectURI)}
	for _, a := range s.accounts() {
		label := a.Label
		if label == "" {
			label = a.ID
		}
		d.Accounts = append(d.Accounts, pageAccount{ID: a.ID, Label: label, Checked: picked == nil || slices.Contains(picked, a.ID)})
	}
	return d
}

// knownRedirect is https on Claude's hosts, or http(s) on loopback. An app
// scheme never counts: any site can register a handler for one.
func knownRedirect(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	h := strings.ToLower(u.Hostname())
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		if h == "localhost" || h == "127.0.0.1" || h == "::1" {
			return true
		}
	}
	if strings.ToLower(u.Scheme) != "https" {
		return false
	}
	for _, k := range knownHosts {
		if h == k || strings.HasSuffix(h, "."+k) {
			return true
		}
	}
	return false
}

// hostOf is what the page and the dashboard show for a redirect: the host
// for http(s), the scheme too for anything else.
func hostOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		return u.Host
	}
	return u.Scheme + "://" + u.Host
}

// identityPage is the consent page's answer when nobody is signed in.
func identityPage(status int) pageData {
	if status == http.StatusServiceUnavailable {
		return pageData{Error: "Cloudflare Access belum diatur di server ini."}
	}
	return pageData{Error: "Masuk lewat Cloudflare Access dulu, lalu hubungkan ulang dari aplikasinya."}
}

// sameOrigin refuses a cross-site form post. Sec-Fetch-Site comes first:
// browsers send it whatever the referrer policy, while Origin turns "null"
// under some policies. Neither header means a non-browser client, which
// holds no Access cookie anyway.
func (s *Server) sameOrigin(r *http.Request) bool {
	if site := r.Header.Get("sec-fetch-site"); site != "" {
		return site == "same-origin"
	}
	if o := r.Header.Get("origin"); o != "" {
		return o == s.Base(r)
	}
	return true
}

func (s *Server) decide(w http.ResponseWriter, r *http.Request) error {
	email, status, _ := s.o.Identity(r)
	if email == "" {
		return s.page(w, status, identityPage(status))
	}
	if !s.sameOrigin(r) {
		return s.page(w, http.StatusForbidden, pageData{Error: again("Permintaan ini datang dari situs lain.")})
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil {
		return s.page(w, http.StatusBadRequest, pageData{Error: again("Formulir tidak bisa dibaca.")})
	}
	ctx := r.Context()
	p, err := s.o.Store.takePending(ctx, r.PostForm.Get("request"))
	now := s.o.Now()
	if errors.Is(err, errNotFound) || (err == nil && (p.ExpiresAt < now || p.Email != email)) {
		return s.page(w, http.StatusBadRequest, pageData{Error: again("Permintaan ini sudah kedaluwarsa.")})
	}
	if err != nil {
		return err
	}
	params := url.Values{"iss": {s.Base(r)}}
	if p.State != "" {
		params.Set("state", p.State)
	}
	if r.PostForm.Get("action") != "allow" {
		params.Set("error", "access_denied")
		params.Set("error_description", "the person declined")
		return redirectWith(w, r, p.RedirectURI, params, http.StatusSeeOther)
	}
	known := map[string]bool{}
	for _, a := range s.accounts() {
		known[a.ID] = true
	}
	var picked []string
	for _, id := range r.PostForm["account"] {
		if known[id] && !slices.Contains(picked, id) {
			picked = append(picked, id)
		}
	}
	c, err := s.o.Store.client(ctx, p.ClientID)
	if errors.Is(err, errNotFound) {
		return s.page(w, http.StatusBadRequest, pageData{Error: "Aplikasi ini belum terdaftar. Hubungkan ulang dari aplikasinya."})
	}
	if err != nil {
		return err
	}
	if len(picked) == 0 {
		// Show the page again with a fresh request; the old one is spent.
		p.ID, p.ExpiresAt = secret(24), now+consentTTL
		if err := s.o.Store.addPending(ctx, *p); err != nil {
			return err
		}
		return s.page(w, http.StatusBadRequest, s.consentData(c, *p, email, []string{}, "Pilih minimal satu akun."))
	}
	g := Grant{ID: randomID(), ClientID: c.ID, Email: email, Host: hostOf(p.RedirectURI), Accounts: picked, Scopes: []string{tokens.ScopeRead}, CreatedAt: now}
	code := codePrefix + secret(32)
	if err := s.o.Store.addGrant(ctx, g, hash(code), codeRow(c.ID, p, now)); err != nil {
		return err
	}
	s.o.Log(fmt.Sprintf("[oauth] %s allowed %q on %s", email, c.Name, strings.Join(picked, ",")))
	params.Set("code", code)
	return redirectWith(w, r, p.RedirectURI, params, http.StatusSeeOther)
}

func codeRow(clientID string, p *pending, now int64) code {
	return code{ClientID: clientID, RedirectURI: p.RedirectURI, CodeChallenge: p.CodeChallenge, ExpiresAt: now + codeTTL}
}

// --- token ---

// clientAuth finds the client a token request is for and checks its secret.
func (s *Server) clientAuth(r *http.Request) (*Client, string) {
	id, sec, basic := r.BasicAuth()
	if basic {
		id, _ = url.QueryUnescape(id)
		sec, _ = url.QueryUnescape(sec)
	} else {
		id, sec = r.PostForm.Get("client_id"), r.PostForm.Get("client_secret")
	}
	if id == "" {
		return nil, "client_id is required"
	}
	c, err := s.o.Store.client(r.Context(), id)
	if err != nil {
		return nil, "unknown client"
	}
	if c.AuthMethod == "none" {
		return c, ""
	}
	if sec == "" || subtle.ConstantTimeCompare([]byte(hash(sec)), []byte(c.SecretHash)) != 1 {
		return nil, "bad client secret"
	}
	return c, ""
}

func pkceOK(verifier, challenge string) bool {
	if len(verifier) < 43 || len(verifier) > 128 {
		return false
	}
	sum := sha256.Sum256([]byte(verifier))
	got := base64.RawURLEncoding.EncodeToString(sum[:])
	return subtle.ConstantTimeCompare([]byte(got), []byte(challenge)) == 1
}

func (s *Server) token(w http.ResponseWriter, r *http.Request) error {
	if err := r.ParseForm(); err != nil {
		return oauthError(w, http.StatusBadRequest, "invalid_request", "body must be form-encoded")
	}
	c, why := s.clientAuth(r)
	if c == nil {
		return oauthError(w, http.StatusUnauthorized, "invalid_client", why)
	}
	if res := r.PostForm.Get("resource"); res != "" && strings.TrimRight(res, "/") != s.Resource(r) {
		return oauthError(w, http.StatusBadRequest, "invalid_target", "resource must be "+s.Resource(r))
	}
	if err := s.o.Store.prune(r.Context(), s.o.Now()); err != nil {
		return err
	}
	switch r.PostForm.Get("grant_type") {
	case "authorization_code":
		return s.exchange(w, r, c)
	case "refresh_token":
		return s.refresh(w, r, c)
	}
	return oauthError(w, http.StatusBadRequest, "unsupported_grant_type", "grant_type must be authorization_code or refresh_token")
}

func (s *Server) exchange(w http.ResponseWriter, r *http.Request, c *Client) error {
	ctx := r.Context()
	now := s.o.Now()
	var why string
	cd, err := s.o.Store.useCode(ctx, hash(r.PostForm.Get("code")), now, func(cd *code) bool {
		switch {
		case cd.ExpiresAt < now:
			why = "code expired"
		case cd.ClientID != c.ID:
			why = "code was issued to another client"
		case r.PostForm.Has("redirect_uri") && r.PostForm.Get("redirect_uri") != cd.RedirectURI:
			why = "redirect_uri does not match"
		case !pkceOK(r.PostForm.Get("code_verifier"), cd.CodeChallenge):
			why = "code_verifier does not match"
		}
		return why == ""
	})
	if errors.Is(err, errNotFound) {
		return oauthError(w, http.StatusBadRequest, "invalid_grant", "unknown code")
	}
	if err != nil {
		return err
	}
	if cd.UsedAt != nil {
		// A code used twice may have been stolen: end what the first use got.
		if _, err := s.o.Store.RevokeGrant(ctx, cd.GrantID, now); err != nil {
			return err
		}
		return oauthError(w, http.StatusBadRequest, "invalid_grant", "code already used")
	}
	if why != "" {
		return oauthError(w, http.StatusBadRequest, "invalid_grant", why)
	}
	at, rt, pair := newPair(now)
	if err := s.o.Store.addTokens(ctx, cd.GrantID, pair...); err != nil {
		return err
	}
	return tokenAnswer(w, at, rt)
}

func (s *Server) refresh(w http.ResponseWriter, r *http.Request, c *Client) error {
	ctx := r.Context()
	now := s.o.Now()
	raw := r.PostForm.Get("refresh_token")
	if !strings.HasPrefix(raw, refreshPrefix) {
		return oauthError(w, http.StatusBadRequest, "invalid_grant", "unknown refresh token")
	}
	t, err := s.o.Store.token(ctx, hash(raw))
	if errors.Is(err, errNotFound) {
		return oauthError(w, http.StatusBadRequest, "invalid_grant", "unknown refresh token")
	}
	if err != nil {
		return err
	}
	if t.Kind != "refresh" || t.Grant.ClientID != c.ID {
		return oauthError(w, http.StatusBadRequest, "invalid_grant", "unknown refresh token")
	}
	if t.RevokedAt != nil && t.Grant.RevokedAt == nil && now-*t.RevokedAt > reuseGrace {
		// A rotated-out token came back: someone else may hold its successor.
		if _, err := s.o.Store.RevokeGrant(ctx, t.Grant.ID, now); err != nil {
			return err
		}
		s.o.Log(fmt.Sprintf("[oauth] refresh token reused for grant %s; revoked it", t.Grant.ID))
	}
	if t.RevokedAt != nil || t.Grant.RevokedAt != nil || t.ExpiresAt < now {
		return oauthError(w, http.StatusBadRequest, "invalid_grant", "refresh token is no longer valid")
	}
	at, rt, pair := newPair(now)
	won, err := s.o.Store.rotate(ctx, t.Hash, t.Grant.ID, now, pair...)
	if err != nil {
		return err
	}
	if !won {
		return oauthError(w, http.StatusBadRequest, "invalid_grant", "refresh token is no longer valid")
	}
	return tokenAnswer(w, at, rt)
}

func newPair(now int64) (string, string, []token) {
	at, rt := accessPrefix+secret(32), refreshPrefix+secret(32)
	return at, rt, []token{
		{Hash: hash(at), Kind: "access", ExpiresAt: now + accessTTL},
		{Hash: hash(rt), Kind: "refresh", ExpiresAt: now + refreshTTL},
	}
}

func tokenAnswer(w http.ResponseWriter, at, rt string) error {
	return writeJSON(w, http.StatusOK, map[string]any{
		"access_token":  at,
		"token_type":    "Bearer",
		"expires_in":    accessTTL / 1000,
		"refresh_token": rt,
		"scope":         tokens.ScopeRead,
	})
}

func (s *Server) revoke(w http.ResponseWriter, r *http.Request) error {
	if err := r.ParseForm(); err != nil {
		return oauthError(w, http.StatusBadRequest, "invalid_request", "body must be form-encoded")
	}
	c, why := s.clientAuth(r)
	if c == nil {
		return oauthError(w, http.StatusUnauthorized, "invalid_client", why)
	}
	ctx := r.Context()
	now := s.o.Now()
	t, err := s.o.Store.token(ctx, hash(r.PostForm.Get("token")))
	if err == nil && t.Grant.ClientID == c.ID {
		if t.Kind == "refresh" {
			_, err = s.o.Store.RevokeGrant(ctx, t.Grant.ID, now)
		} else {
			_, err = s.o.Store.revokeToken(ctx, t.Hash, now)
		}
		if err != nil {
			return err
		}
	} else if err != nil && !errors.Is(err, errNotFound) {
		return err
	}
	// RFC 7009: 200 whether or not the token was known.
	w.Header().Set("cache-control", "no-store")
	w.WriteHeader(http.StatusOK)
	return nil
}

// --- verifying ---

// Verify returns the principal an access token stands for, or nil. It is a
// tokens.Source for /mcp.
func (s *Server) Verify(raw string) *tokens.Principal {
	if !strings.HasPrefix(raw, accessPrefix) {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	t, err := s.o.Store.token(ctx, hash(raw))
	if err != nil {
		if !errors.Is(err, errNotFound) {
			s.o.Log(fmt.Sprintf("[oauth] verify: %v", err))
		}
		return nil
	}
	now := s.o.Now()
	if t.Kind != "access" || t.RevokedAt != nil || t.Grant.RevokedAt != nil || t.ExpiresAt < now {
		return nil
	}
	if t.Grant.LastUsedAt == nil || now-*t.Grant.LastUsedAt > 60_000 {
		if err := s.o.Store.touchGrant(ctx, t.Grant.ID, now); err != nil {
			s.o.Log(fmt.Sprintf("[oauth] touch: %v", err))
		}
	}
	return &tokens.Principal{
		Kind:     "oauth",
		Name:     t.Grant.ClientName + "/" + t.Grant.Email,
		Accounts: slices.Clone(t.Grant.Accounts),
		Scopes:   slices.Clone(t.Grant.Scopes),
	}
}

// Count is 1: OAuth is on, so /mcp has a way in even with no file tokens.
func (s *Server) Count() int { return 1 }
