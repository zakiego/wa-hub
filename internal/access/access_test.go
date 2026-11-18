package access

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

const (
	team = "zakiego.cloudflareaccess.com"
	aud  = "aud-tag-123"
)

var now = int64(1794549600000) // 2026-11-13T06:00:00Z

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// jwt signs claims the way Cloudflare does.
func jwt(t testing.TB, key *rsa.PrivateKey, claims map[string]any, kid string) string {
	enc := func(v any) string {
		b, _ := json.Marshal(v)
		return base64.RawURLEncoding.EncodeToString(b)
	}
	head := enc(map[string]any{"alg": "RS256", "kid": kid, "typ": "JWT"}) + "." + enc(claims)
	sum := sha256.Sum256([]byte(head))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	return head + "." + base64.RawURLEncoding.EncodeToString(sig)
}

type fixture struct {
	key, other *rsa.PrivateKey
	fetches    atomic.Int64
	client     *http.Client
}

func newFixture(t *testing.T) *fixture {
	key, _ := rsa.GenerateKey(rand.Reader, 2048)
	other, _ := rsa.GenerateKey(rand.Reader, 2048)
	f := &fixture{key: key, other: other}
	certs := map[string]any{"keys": []map[string]any{{
		"kty": "RSA", "kid": "k1", "alg": "RS256",
		"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
		"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
	}}}
	f.client = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		f.fetches.Add(1)
		if got := r.URL.String(); got != "https://"+team+"/cdn-cgi/access/certs" {
			t.Errorf("fetched %s", got)
		}
		rec := httptest.NewRecorder()
		rec.Header().Set("content-type", "application/json")
		json.NewEncoder(rec).Encode(certs)
		return rec.Result(), nil
	})}
	return f
}

func good() map[string]any {
	return map[string]any{"aud": []string{aud}, "iss": "https://" + team, "exp": now/1000 + 600, "email": "Zaki@Example.com"}
}

func with(c map[string]any, k string, v any) map[string]any {
	c[k] = v
	return c
}

// Node: "refuses a missing, forged, expired, wrong-audience or unlisted token".
func TestRefusesBadTokens(t *testing.T) {
	f := newFixture(t)
	v := New(Config{TeamDomain: team, Aud: aud, Emails: []string{"zaki@example.com"}, HTTP: f.client, Now: func() int64 { return now }})
	ctx := context.Background()
	if email, ok := v.Verify(ctx, jwt(t, f.key, good(), "k1")); !ok || email != "zaki@example.com" {
		t.Fatalf("good token: %q %v", email, ok)
	}
	cases := map[string]string{
		"missing":              "",
		"not a jwt":            "not.a.jwt",
		"forged":               jwt(t, f.other, good(), "k1"),
		"expired":              jwt(t, f.key, with(good(), "exp", now/1000-1), "k1"),
		"audience":             jwt(t, f.key, with(good(), "aud", []string{"other"}), "k1"),
		"issuer":               jwt(t, f.key, with(good(), "iss", "https://evil.cloudflareaccess.com"), "k1"),
		"not in ACCESS_EMAILS": jwt(t, f.key, with(good(), "email", "someone@else.com"), "k1"),
		"unknown key":          jwt(t, f.key, good(), "unknown-kid"),
		"no email":             jwt(t, f.key, with(good(), "email", ""), "k1"),
		"not yet valid":        jwt(t, f.key, with(good(), "nbf", now/1000+120), "k1"),
	}
	for name, tok := range cases {
		if _, ok := v.Verify(ctx, tok); ok {
			t.Errorf("%s: accepted", name)
		}
	}
	// A string audience and a little clock skew pass.
	if _, ok := v.Verify(ctx, jwt(t, f.key, with(with(good(), "aud", aud), "nbf", now/1000+30), "k1")); !ok {
		t.Error("string aud with nbf inside the skew")
	}
}

// Node: "caches the team's keys instead of fetching them per request".
func TestCachesTheTeamsKeys(t *testing.T) {
	f := newFixture(t)
	clock := now
	v := New(Config{TeamDomain: "https://" + team + "/", Aud: aud, HTTP: f.client, Now: func() int64 { return clock }})
	for range 5 {
		if _, ok := v.Verify(context.Background(), jwt(t, f.key, good(), "k1")); !ok {
			t.Fatal("refused")
		}
	}
	if n := f.fetches.Load(); n != 1 {
		t.Fatalf("%d fetches, want 1", n)
	}
	// An unknown kid inside the first minute doesn't refetch; after it, once.
	v.Verify(context.Background(), jwt(t, f.key, good(), "k2"))
	if n := f.fetches.Load(); n != 1 {
		t.Fatalf("%d fetches inside a minute", n)
	}
	clock += 61_000
	v.Verify(context.Background(), jwt(t, f.key, good(), "k2"))
	if n := f.fetches.Load(); n != 2 {
		t.Fatalf("%d fetches after a minute", n)
	}
}

func TestFromEnv(t *testing.T) {
	env := map[string]string{"ACCESS_TEAM_DOMAIN": team}
	get := func(k string) string { return env[k] }
	if FromEnv(get, func() int64 { return now }) != nil {
		t.Fatal("no AUD, no verifier")
	}
	env["ACCESS_AUD"] = aud
	env["ACCESS_EMAILS"] = " A@B.com, ,c@d.com"
	v := FromEnv(get, func() int64 { return now }).(*verifier)
	if len(v.cfg.Emails) != 2 || v.cfg.Emails[0] != "a@b.com" || v.issuer != "https://"+team {
		t.Fatalf("%+v %s", v.cfg.Emails, v.issuer)
	}
}
