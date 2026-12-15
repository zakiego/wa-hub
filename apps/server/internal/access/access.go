// Package access verifies Cloudflare Access for the dashboard (ADR 0004).
// Access sits in front of /app and adds a signed JWT to every request it lets
// through, in the Cf-Access-Jwt-Assertion header. The app checks it itself
// rather than trusting the tunnel: the signature against the team's public
// keys, the audience, the issuer and the expiry. A valid identity reads and
// triages every account.
//
// Config: ACCESS_TEAM_DOMAIN (<team>.cloudflareaccess.com), ACCESS_AUD (the
// application's audience tag) and, optionally, ACCESS_EMAILS (a comma list
// the email must be in, a second lock behind the Access policy). Ported from
// src/api/access.ts, standard library only.
package access

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
)

// Verifier checks one Access JWT and returns the lowercased email it carries.
type Verifier interface {
	Verify(ctx context.Context, jwt string) (email string, ok bool)
}

// Config is one Access application.
type Config struct {
	TeamDomain string
	Aud        string
	// Emails, lowercased; empty allows any identity Access let through.
	Emails []string
	// HTTP fetches the team's keys; nil means http.DefaultClient.
	HTTP *http.Client
	// Now is the clock in epoch ms.
	Now func() int64
}

const (
	certsTTLMs = 60 * 60_000
	earlyMs    = 60_000
)

// FromEnv is the verifier the environment configures, or nil when
// ACCESS_TEAM_DOMAIN or ACCESS_AUD is unset. now is the clock in epoch ms.
func FromEnv(getenv func(string) string, now func() int64) Verifier {
	team, aud := getenv("ACCESS_TEAM_DOMAIN"), getenv("ACCESS_AUD")
	if team == "" || aud == "" {
		return nil
	}
	var emails []string
	for _, e := range strings.Split(getenv("ACCESS_EMAILS"), ",") {
		if e = strings.ToLower(strings.TrimSpace(e)); e != "" {
			emails = append(emails, e)
		}
	}
	return New(Config{TeamDomain: team, Aud: aud, Emails: emails, Now: now})
}

var (
	schemeRe = regexp.MustCompile(`^https?://`)
	slashRe  = regexp.MustCompile(`/+$`)
)

type verifier struct {
	cfg    Config
	issuer string

	mu        sync.Mutex
	keys      map[string]*rsa.PublicKey
	fetchedAt int64
}

// New builds a verifier for cfg.
func New(cfg Config) Verifier {
	if cfg.HTTP == nil {
		cfg.HTTP = http.DefaultClient
	}
	host := slashRe.ReplaceAllString(schemeRe.ReplaceAllString(cfg.TeamDomain, ""), "")
	return &verifier{cfg: cfg, issuer: "https://" + host, keys: map[string]*rsa.PublicKey{}}
}

// keyFor refreshes the keys on a schedule, and once early when a kid is
// unknown (Access rotates keys).
func (v *verifier) keyFor(ctx context.Context, kid string) *rsa.PublicKey {
	v.mu.Lock()
	defer v.mu.Unlock()
	now := v.cfg.Now()
	_, known := v.keys[kid]
	if now-v.fetchedAt > certsTTLMs || (!known && now-v.fetchedAt > earlyMs) {
		if keys, err := v.fetch(ctx); err == nil {
			v.keys = keys
			v.fetchedAt = now
		}
	}
	return v.keys[kid]
}

type jwk struct {
	Kid string `json:"kid"`
	Kty string `json:"kty"`
	N   string `json:"n"`
	E   string `json:"e"`
}

func (v *verifier) fetch(ctx context.Context) (map[string]*rsa.PublicKey, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, v.issuer+"/cdn-cgi/access/certs", nil)
	if err != nil {
		return nil, err
	}
	res, err := v.cfg.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return nil, fmt.Errorf("access certs: HTTP %d", res.StatusCode)
	}
	var body struct {
		Keys []jwk `json:"keys"`
	}
	if err := json.NewDecoder(res.Body).Decode(&body); err != nil {
		return nil, err
	}
	keys := map[string]*rsa.PublicKey{}
	for _, k := range body.Keys {
		if k.Kid == "" || k.Kty != "RSA" {
			continue
		}
		n, err1 := b64url(k.N)
		e, err2 := b64url(k.E)
		if err1 != nil || err2 != nil || len(n) == 0 || len(e) == 0 || len(e) > 4 {
			continue
		}
		keys[k.Kid] = &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
	}
	return keys, nil
}

func b64url(s string) ([]byte, error) {
	return base64.RawURLEncoding.DecodeString(strings.TrimRight(s, "="))
}

func (v *verifier) Verify(ctx context.Context, jwt string) (string, bool) {
	parts := strings.Split(jwt, ".")
	if len(parts) != 3 {
		return "", false
	}
	var header struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	var claims map[string]any
	hb, err1 := b64url(parts[0])
	pb, err2 := b64url(parts[1])
	sig, err3 := b64url(parts[2])
	if err1 != nil || err2 != nil || err3 != nil || json.Unmarshal(hb, &header) != nil || json.Unmarshal(pb, &claims) != nil {
		return "", false
	}
	if header.Alg != "RS256" || header.Kid == "" {
		return "", false
	}
	key := v.keyFor(ctx, header.Kid)
	if key == nil {
		return "", false
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if rsa.VerifyPKCS1v15(key, crypto.SHA256, sum[:], sig) != nil {
		return "", false
	}
	var aud []any
	switch a := claims["aud"].(type) {
	case []any:
		aud = a
	default:
		aud = []any{a}
	}
	if !slices.Contains(aud, any(v.cfg.Aud)) {
		return "", false
	}
	if iss, _ := claims["iss"].(string); iss != v.issuer {
		return "", false
	}
	t := float64(v.cfg.Now()) / 1000
	exp, ok := claims["exp"].(float64)
	if !ok || exp < t {
		return "", false
	}
	if nbf, ok := claims["nbf"].(float64); ok && nbf > t+60 {
		return "", false
	}
	var email string
	switch e := claims["email"].(type) {
	case nil:
	case string:
		email = e
	default:
		email = fmt.Sprint(e)
	}
	email = strings.ToLower(email)
	if email == "" {
		return "", false
	}
	if len(v.cfg.Emails) > 0 && !slices.Contains(v.cfg.Emails, email) {
		return "", false
	}
	return email, true
}
