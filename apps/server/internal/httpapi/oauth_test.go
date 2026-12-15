package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/zakiego/wa-hub/internal/oauth"
)

const (
	callback = "https://claude.ai/api/mcp/auth_callback"
	verifier = "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXkdBjftJeZ4CVP"
)

func challengeOf(v string) string {
	sum := sha256.Sum256([]byte(v))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// oauthHub is the MCP hub with OAuth on, a dev identity for the consent
// page, and a clock the test moves.
type oauthHub struct {
	*mcpHub
	clock *int64
	c     *http.Client // never follows redirects
}

func newOAuthHub(t *testing.T) *oauthHub {
	t.Helper()
	st, err := oauth.Open(context.Background(), filepath.Join(t.TempDir(), "oauth.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	clock := NOW
	h := newMCPHub(t, nil, func(o *Options) {
		o.OAuth = st
		o.DevIdentity = "zaki@example.com"
		o.Now = func() int64 { return clock }
		o.Log = func(l string) { t.Log(l) }
	})
	return &oauthHub{mcpHub: h, clock: &clock, c: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

func (h *oauthHub) do(t *testing.T, method, path string, body io.Reader, header map[string]string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(method, h.srv.URL+path, body)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	res, err := h.c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { res.Body.Close() })
	return res
}

func readJSON(t *testing.T, res *http.Response) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.NewDecoder(res.Body).Decode(&m); err != nil {
		t.Fatalf("%d: %v", res.StatusCode, err)
	}
	return m
}

func (h *oauthHub) form(t *testing.T, path string, v url.Values, origin string) *http.Response {
	t.Helper()
	hdr := map[string]string{"content-type": "application/x-www-form-urlencoded"}
	if origin != "" {
		hdr["origin"] = origin
	}
	return h.do(t, "POST", path, strings.NewReader(v.Encode()), hdr)
}

func (h *oauthHub) register(t *testing.T) string {
	t.Helper()
	res := h.do(t, "POST", "/oauth/register", strings.NewReader(`{"client_name":"Claude","redirect_uris":["`+callback+`"],"token_endpoint_auth_method":"none","scope":"claudeai"}`), map[string]string{"content-type": "application/json"})
	if res.StatusCode != 201 {
		b, _ := io.ReadAll(res.Body)
		t.Fatalf("register: %d %s", res.StatusCode, b)
	}
	return readJSON(t, res)["client_id"].(string)
}

var requestRe = regexp.MustCompile(`name="request" value="([^"]+)"`)

// consent opens the consent page and returns its request id.
func (h *oauthHub) consent(t *testing.T, client string) string {
	t.Helper()
	q := url.Values{"response_type": {"code"}, "client_id": {client}, "redirect_uri": {callback}, "state": {"st8"},
		"code_challenge": {challengeOf(verifier)}, "code_challenge_method": {"S256"}, "resource": {h.srv.URL + "/mcp"}}
	res := h.do(t, "GET", "/app/oauth/authorize?"+q.Encode(), nil, nil)
	b, _ := io.ReadAll(res.Body)
	if res.StatusCode != 200 {
		t.Fatalf("authorize: %d %s", res.StatusCode, b)
	}
	m := requestRe.FindSubmatch(b)
	if m == nil {
		t.Fatalf("no request id in %s", b)
	}
	return string(m[1])
}

// allow approves accounts and returns the code from the redirect.
func (h *oauthHub) allow(t *testing.T, request string, accounts ...string) string {
	t.Helper()
	res := h.form(t, "/app/oauth/authorize", url.Values{"request": {request}, "action": {"allow"}, "account": accounts}, h.srv.URL)
	if res.StatusCode != 303 {
		b, _ := io.ReadAll(res.Body)
		t.Fatalf("allow: %d %s", res.StatusCode, b)
	}
	loc, _ := url.Parse(res.Header.Get("location"))
	if got := loc.Scheme + "://" + loc.Host + loc.Path; got != callback {
		t.Fatalf("redirect to %s", got)
	}
	if loc.Query().Get("state") != "st8" || loc.Query().Get("iss") != h.srv.URL {
		t.Fatalf("redirect query %s", loc.RawQuery)
	}
	return loc.Query().Get("code")
}

func (h *oauthHub) exchange(t *testing.T, client, code, v string) *http.Response {
	t.Helper()
	return h.form(t, "/oauth/token", url.Values{"grant_type": {"authorization_code"}, "client_id": {client}, "code": {code}, "code_verifier": {v}, "redirect_uri": {callback}}, "")
}

func TestOAuthDiscovery(t *testing.T) {
	h := newOAuthHub(t)
	res := h.do(t, "POST", "/mcp", strings.NewReader("{}"), map[string]string{"content-type": "application/json"})
	want(t, "status", res.StatusCode, 401)
	want(t, "challenge", res.Header.Get("www-authenticate"), `Bearer realm="wa-hub", resource_metadata="`+h.srv.URL+`/.well-known/oauth-protected-resource/mcp"`)

	for _, p := range []string{"/.well-known/oauth-protected-resource/mcp", "/.well-known/oauth-protected-resource"} {
		m := readJSON(t, h.do(t, "GET", p, nil, nil))
		want(t, p+" resource", m["resource"], h.srv.URL+"/mcp")
		want(t, p+" servers", m["authorization_servers"].([]any)[0], h.srv.URL)
	}
	m := readJSON(t, h.do(t, "GET", "/.well-known/oauth-authorization-server", nil, nil))
	want(t, "issuer", m["issuer"], h.srv.URL)
	want(t, "authorize", m["authorization_endpoint"], h.srv.URL+"/app/oauth/authorize")
	want(t, "register", m["registration_endpoint"], h.srv.URL+"/oauth/register")
	want(t, "pkce", m["code_challenge_methods_supported"].([]any)[0], "S256")
	want(t, "unknown well-known", h.do(t, "GET", "/.well-known/nope", nil, nil).StatusCode, 404)
}

func TestOAuthFlowReadsOnlyThePickedAccounts(t *testing.T) {
	h := newOAuthHub(t)
	client := h.register(t)
	code := h.allow(t, h.consent(t, client), "vorneo")

	res := h.exchange(t, client, code, verifier)
	want(t, "token status", res.StatusCode, 200)
	tok := readJSON(t, res)
	at, rt := tok["access_token"].(string), tok["refresh_token"].(string)
	want(t, "type", tok["token_type"], "Bearer")

	s := h.connect(at)
	accs := textOf(callTool(t, s, "list_accounts", nil))
	if !strings.Contains(accs, "vorneo") || strings.Contains(accs, "personal") {
		t.Fatalf("list_accounts: %s", accs)
	}
	match(t, "personal denied", `No account "personal"`, textOf(callTool(t, s, "list_chats", map[string]any{"account": "personal"})))

	// The token is for /mcp only.
	want(t, "/v1 with oauth token", h.do(t, "GET", "/v1/accounts", nil, map[string]string{"authorization": "Bearer " + at}).StatusCode, 401)

	// The code is single use, and a second use ends the grant.
	want(t, "code reuse", h.exchange(t, client, code, verifier).StatusCode, 400)
	want(t, "token after reuse", h.do(t, "POST", "/mcp", strings.NewReader("{}"), map[string]string{"authorization": "Bearer " + at, "content-type": "application/json"}).StatusCode, 401)
	_ = rt
}

func TestOAuthRefreshRotatesAndRevokeEnds(t *testing.T) {
	h := newOAuthHub(t)
	client := h.register(t)
	tok := readJSON(t, h.exchange(t, client, h.allow(t, h.consent(t, client), "vorneo", "personal"), verifier))
	rt := tok["refresh_token"].(string)

	// Past the access token's hour, it stops working; refresh gives a new pair.
	*h.clock += 2 * 60 * 60 * 1000
	mcpCall := func(at string) int {
		return h.do(t, "POST", "/mcp", strings.NewReader("{}"), map[string]string{"authorization": "Bearer " + at, "content-type": "application/json"}).StatusCode
	}
	want(t, "expired access", mcpCall(tok["access_token"].(string)), 401)
	res := h.form(t, "/oauth/token", url.Values{"grant_type": {"refresh_token"}, "client_id": {client}, "refresh_token": {rt}}, "")
	want(t, "refresh", res.StatusCode, 200)
	next := readJSON(t, res)
	h.connect(next["access_token"].(string))
	want(t, "old refresh again", h.form(t, "/oauth/token", url.Values{"grant_type": {"refresh_token"}, "client_id": {client}, "refresh_token": {rt}}, "").StatusCode, 400)

	// The dashboard lists the grant and revokes it.
	list := readJSON(t, h.do(t, "GET", "/app/api/connections", nil, nil))
	conns := list["connections"].([]any)
	want(t, "connections", len(conns), 1)
	g := conns[0].(map[string]any)
	want(t, "client", g["client"], "Claude")
	want(t, "host", g["host"], "claude.ai")
	want(t, "mcpUrl", list["mcpUrl"], h.srv.URL+"/mcp")
	want(t, "revoke", h.do(t, "DELETE", "/app/api/connections/"+g["id"].(string), nil, nil).StatusCode, 200)
	want(t, "revoke again", h.do(t, "DELETE", "/app/api/connections/"+g["id"].(string), nil, nil).StatusCode, 404)
	want(t, "access after revoke", mcpCall(next["access_token"].(string)), 401)
	want(t, "refresh after revoke", h.form(t, "/oauth/token", url.Values{"grant_type": {"refresh_token"}, "client_id": {client}, "refresh_token": {next["refresh_token"].(string)}}, "").StatusCode, 400)
	want(t, "empty list", len(readJSON(t, h.do(t, "GET", "/app/api/connections", nil, nil))["connections"].([]any)), 0)
}

func TestOAuthRefusals(t *testing.T) {
	h := newOAuthHub(t)
	client := h.register(t)

	// A wrong verifier or another client can't burn the code: the real
	// exchange still works after them.
	code := h.allow(t, h.consent(t, client), "vorneo")
	want(t, "bad verifier", h.exchange(t, client, code, strings.Repeat("x", 50)).StatusCode, 400)
	want(t, "other client", h.exchange(t, h.register(t), code, verifier).StatusCode, 400)
	want(t, "real exchange", h.exchange(t, client, code, verifier).StatusCode, 200)

	// A form posted from another site.
	res := h.form(t, "/app/oauth/authorize", url.Values{"request": {h.consent(t, client)}, "action": {"allow"}, "account": {"vorneo"}}, "https://evil.example")
	want(t, "cross-site post", res.StatusCode, 403)
	res = h.do(t, "POST", "/app/oauth/authorize", strings.NewReader(url.Values{"request": {h.consent(t, client)}, "action": {"allow"}, "account": {"vorneo"}}.Encode()),
		map[string]string{"content-type": "application/x-www-form-urlencoded", "origin": "null", "sec-fetch-site": "cross-site"})
	want(t, "cross-site fetch metadata", res.StatusCode, 403)

	// Cancel goes back with access_denied.
	res = h.form(t, "/app/oauth/authorize", url.Values{"request": {h.consent(t, client)}, "action": {"deny"}}, h.srv.URL)
	want(t, "deny status", res.StatusCode, 303)
	loc, _ := url.Parse(res.Header.Get("location"))
	want(t, "deny error", loc.Query().Get("error"), "access_denied")

	// No account picked: the page again, nothing issued.
	res = h.form(t, "/app/oauth/authorize", url.Values{"request": {h.consent(t, client)}, "action": {"allow"}}, h.srv.URL)
	want(t, "no account", res.StatusCode, 400)

	// An expired consent.
	req := h.consent(t, client)
	*h.clock += 11 * 60 * 1000
	want(t, "expired consent", h.form(t, "/app/oauth/authorize", url.Values{"request": {req}, "action": {"allow"}, "account": {"vorneo"}}, h.srv.URL).StatusCode, 400)

	// Authorize with an unregistered redirect is an error page, never a redirect.
	q := url.Values{"response_type": {"code"}, "client_id": {client}, "redirect_uri": {"https://evil.example/cb"}, "code_challenge": {challengeOf(verifier)}, "code_challenge_method": {"S256"}}
	want(t, "bad redirect", h.do(t, "GET", "/app/oauth/authorize?"+q.Encode(), nil, nil).StatusCode, 400)

	// No PKCE, or a bad response_type, is an error page, never a redirect.
	q = url.Values{"response_type": {"code"}, "client_id": {client}, "redirect_uri": {callback}}
	want(t, "no pkce", h.do(t, "GET", "/app/oauth/authorize?"+q.Encode(), nil, nil).StatusCode, 400)
	q = url.Values{"response_type": {"token"}, "client_id": {client}, "redirect_uri": {callback}, "code_challenge": {challengeOf(verifier)}, "code_challenge_method": {"S256"}}
	want(t, "bad response_type", h.do(t, "GET", "/app/oauth/authorize?"+q.Encode(), nil, nil).StatusCode, 400)

	// Registration refuses plain http off loopback.
	res = h.do(t, "POST", "/oauth/register", strings.NewReader(`{"redirect_uris":["http://evil.example/cb"]}`), nil)
	want(t, "http redirect", res.StatusCode, 400)
	res = h.do(t, "POST", "/oauth/register", strings.NewReader(`{"redirect_uris":["http://127.0.0.1:3334/cb"]}`), nil)
	want(t, "loopback redirect", res.StatusCode, 201)
}

// Browsers send Origin: null from some referrer policies; Sec-Fetch-Site
// still says same-origin, and that's what counts.
func TestOAuthAllowWorksWithANullOrigin(t *testing.T) {
	h := newOAuthHub(t)
	client := h.register(t)
	res := h.do(t, "POST", "/app/oauth/authorize", strings.NewReader(url.Values{"request": {h.consent(t, client)}, "action": {"allow"}, "account": {"vorneo"}}.Encode()),
		map[string]string{"content-type": "application/x-www-form-urlencoded", "origin": "null", "sec-fetch-site": "same-origin"})
	want(t, "status", res.StatusCode, 303)
}

func TestOAuthRefreshReuseEndsTheGrant(t *testing.T) {
	h := newOAuthHub(t)
	client := h.register(t)
	rt := readJSON(t, h.exchange(t, client, h.allow(t, h.consent(t, client), "vorneo"), verifier))["refresh_token"].(string)
	refresh := func(tok string) *http.Response {
		return h.form(t, "/oauth/token", url.Values{"grant_type": {"refresh_token"}, "client_id": {client}, "refresh_token": {tok}}, "")
	}
	next := readJSON(t, refresh(rt))
	// Inside the grace window a retry with the old token only fails.
	want(t, "retry in grace", refresh(rt).StatusCode, 400)
	h.connect(next["access_token"].(string))
	// After it, the old token coming back ends the whole grant.
	*h.clock += 60_000
	want(t, "reuse", refresh(rt).StatusCode, 400)
	want(t, "successor after reuse", refresh(next["refresh_token"].(string)).StatusCode, 400)
	res := h.do(t, "POST", "/mcp", strings.NewReader("{}"), map[string]string{"authorization": "Bearer " + next["access_token"].(string), "content-type": "application/json"})
	want(t, "access after reuse", res.StatusCode, 401)
	if !strings.Contains(res.Header.Get("www-authenticate"), `error="invalid_token"`) {
		t.Fatalf("challenge %q", res.Header.Get("www-authenticate"))
	}
}

func TestOAuthConsentWarnsOnAStrangeHost(t *testing.T) {
	h := newOAuthHub(t)
	res := h.do(t, "POST", "/oauth/register", strings.NewReader("{\"client_name\":\"Cla\u202eude\\n\",\"redirect_uris\":[\"https://claude-ai-callback.example/cb\"]}"), nil)
	reg := readJSON(t, res)
	want(t, "name cleaned", reg["client_name"], "Claude")
	cb := "https://claude-ai-callback.example/cb"
	q := url.Values{"response_type": {"code"}, "client_id": {reg["client_id"].(string)}, "redirect_uri": {cb}, "code_challenge": {challengeOf(verifier)}, "code_challenge_method": {"S256"}}
	b, _ := io.ReadAll(h.do(t, "GET", "/app/oauth/authorize?"+q.Encode(), nil, nil).Body)
	if !strings.Contains(string(b), "Bukan Claude") || !strings.Contains(string(b), "claude-ai-callback.example") {
		t.Fatalf("no warning in %s", b)
	}
	b, _ = io.ReadAll(h.do(t, "GET", "/app/oauth/authorize?"+url.Values{"response_type": {"code"}, "client_id": {h.register(t)}, "redirect_uri": {callback}, "code_challenge": {challengeOf(verifier)}, "code_challenge_method": {"S256"}}.Encode(), nil, nil).Body)
	if strings.Contains(string(b), "Bukan Claude") {
		t.Fatal("warned on claude.ai")
	}
	// An app scheme can't borrow Claude's host.
	res = h.do(t, "POST", "/oauth/register", strings.NewReader(`{"client_name":"Claude","redirect_uris":["web+evil://claude.ai/cb"]}`), nil)
	id := readJSON(t, res)["client_id"].(string)
	b, _ = io.ReadAll(h.do(t, "GET", "/app/oauth/authorize?"+url.Values{"response_type": {"code"}, "client_id": {id}, "redirect_uri": {"web+evil://claude.ai/cb"}, "code_challenge": {challengeOf(verifier)}, "code_challenge_method": {"S256"}}.Encode(), nil, nil).Body)
	if !strings.Contains(string(b), "Bukan Claude") || !strings.Contains(string(b), "web&#43;evil://claude.ai") {
		t.Fatalf("app scheme not flagged: %s", b)
	}
}

func TestOAuthNeedsAnIdentity(t *testing.T) {
	h := newOAuthHub(t)
	client := h.register(t)
	// Rebuild with Access set but no JWT on the request.
	k := newAccess(t, []string{"zaki@example.com"})
	app, err := New(Options{Accounts: []AccountCtx{h.v, h.p}, OAuth: mustStore(t), Access: k.verifier, Now: func() int64 { return NOW }, Log: func(string) {}})
	if err != nil {
		t.Fatal(err)
	}
	q := url.Values{"response_type": {"code"}, "client_id": {client}, "redirect_uri": {callback}, "code_challenge": {challengeOf(verifier)}, "code_challenge_method": {"S256"}}
	a := serve(app, "GET", "/app/oauth/authorize?"+q.Encode(), nil, "")
	want(t, "no jwt", a.status, 401)
}

func mustStore(t *testing.T) *oauth.Store {
	t.Helper()
	st, err := oauth.Open(context.Background(), filepath.Join(t.TempDir(), "oauth.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}
