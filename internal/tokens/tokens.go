// Package tokens is wa-hub's own bearer tokens (ADR 0004). A token reads a
// list of accounts, and may also triage them (notes, state, external refs)
// or send text messages from them (ADR 0009). A new token only reads.
// They are stored hashed in a JSON file, a Docker secret on the mini, re-read
// when it changes, so minting and revoking need no restart.
//
//	wah_<id>_<secret>     the token as clients send it
//
//	{ "tokens": [{ "id": "k3x9...", "name": "vorneo-worker", "hash": "<sha256 hex of the whole token>",
//	               "accounts": ["vorneo"], "scopes": ["read"], "createdAt": 1763400000000 }] }
//
// accounts ["*"] reads every account, for Zaki's own agents. Ported from
// src/api/tokens.ts; the file format and the token format are unchanged.
package tokens

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	ScopeRead   = "read"
	ScopeTriage = "triage"
	// ScopeSend lets the holder queue text messages for WhatsApp to send. Never
	// given by default: a person turns it on for one key or one connection.
	ScopeSend = "send"
)

// Record is one token as the file keeps it: never the token itself.
type Record struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Hash      string   `json:"hash"`
	Accounts  []string `json:"accounts"`
	Scopes    []string `json:"scopes"`
	CreatedAt int64    `json:"createdAt"`
}

// Principal is who a request is: a token or a person signed in through Access.
type Principal struct {
	Kind string // "token" or "access"
	// Name is the token's name, or the person's email.
	Name string
	// All reads every account; Accounts is ignored then.
	All      bool
	Accounts []string
	Scopes   []string
}

// CanRead says whether p may read account.
func (p *Principal) CanRead(account string) bool {
	return p != nil && (p.All || slices.Contains(p.Accounts, account))
}

// Can says whether p holds scope on account.
func (p *Principal) Can(account, scope string) bool {
	return p.CanRead(account) && slices.Contains(p.Scopes, scope)
}

// Source verifies tokens.
type Source interface {
	Verify(token string) *Principal
	Count() int
}

// Re is the token format.
var Re = regexp.MustCompile(`^wah_([a-z0-9]{12})_([A-Za-z0-9_-]{32,})$`)

// Hash is the sha256 hex of the whole token.
func Hash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

type memory struct{ records []Record }

// Memory holds tokens in memory, for tests.
func Memory(records []Record) Source { return &memory{records: records} }

func (m *memory) Verify(t string) *Principal { return verifyAgainst(m.records, t) }
func (m *memory) Count() int                 { return len(m.records) }

// FileSource reads tokens from a file, again whenever its mtime or size
// changes. A missing file is no tokens.
type FileSource struct {
	path    string
	mu      sync.Mutex
	seen    string
	records []Record
	err     error
}

// File is the token file at path.
func File(path string) *FileSource { return &FileSource{path: path} }

// Path is the file this source reads.
func (f *FileSource) Path() string { return f.path }

// Load returns the current records, or the error that reading them gave.
func (f *FileSource) Load() ([]Record, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	st, err := os.Stat(f.path)
	if err != nil {
		f.records, f.seen, f.err = nil, "", nil
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		f.err = err
		return nil, err
	}
	stamp := st.ModTime().Format(time.RFC3339Nano) + ":" + strconv.FormatInt(st.Size(), 10)
	if stamp != f.seen {
		b, err := os.ReadFile(f.path)
		if err == nil {
			f.records, err = Parse(b)
		}
		if err != nil {
			f.records, f.err = nil, err
		} else {
			f.err = nil
		}
		f.seen = stamp
	}
	return f.records, f.err
}

// Verify checks token against the file as it is now. A file that can't be
// read or parsed holds no tokens.
func (f *FileSource) Verify(t string) *Principal {
	recs, _ := f.Load()
	return verifyAgainst(recs, t)
}

// Count is how many tokens the file holds; 0 when it can't be read.
func (f *FileSource) Count() int {
	recs, _ := f.Load()
	return len(recs)
}

// Parse reads a token file. Empty text is no tokens.
func Parse(b []byte) ([]Record, error) {
	if strings.TrimSpace(string(b)) == "" {
		return []Record{}, nil
	}
	var doc any
	if err := json.Unmarshal(b, &doc); err != nil {
		return nil, err
	}
	obj, _ := doc.(map[string]any)
	if _, ok := obj["tokens"].([]any); !ok {
		return nil, errors.New(`tokens: expected { "tokens": [...] }`)
	}
	var parsed struct {
		Tokens []Record `json:"tokens"`
	}
	if err := json.Unmarshal(b, &parsed); err != nil {
		return nil, err
	}
	for i := range parsed.Tokens {
		if parsed.Tokens[i].Accounts == nil {
			parsed.Tokens[i].Accounts = []string{}
		}
		if parsed.Tokens[i].Scopes == nil {
			parsed.Tokens[i].Scopes = []string{}
		}
	}
	return parsed.Tokens, nil
}

func verifyAgainst(records []Record, token string) *Principal {
	m := Re.FindStringSubmatch(token)
	if m == nil {
		return nil
	}
	i := slices.IndexFunc(records, func(r Record) bool { return r.ID == m[1] })
	if i < 0 {
		return nil
	}
	rec := records[i]
	got, _ := hex.DecodeString(Hash(token))
	want, err := hex.DecodeString(rec.Hash)
	if err != nil || len(got) != len(want) || subtle.ConstantTimeCompare(got, want) != 1 {
		return nil
	}
	p := &Principal{Kind: "token", Name: rec.Name, Scopes: slices.Clone(rec.Scopes)}
	if slices.Contains(rec.Accounts, "*") {
		p.All = true
	} else {
		p.Accounts = slices.Clone(rec.Accounts)
	}
	if p.Scopes == nil {
		p.Scopes = []string{}
	}
	return p
}

var nonID = regexp.MustCompile(`[^a-z0-9]`)

// Mint makes a new token and its record. The token is shown once; only the
// hash is kept.
func Mint(name string, accounts, scopes []string, now int64) (string, Record) {
	idBytes := make([]byte, 9)
	secret := make([]byte, 32)
	rand.Read(idBytes)
	rand.Read(secret)
	id := nonID.ReplaceAllString(strings.ToLower(base64.RawURLEncoding.EncodeToString(idBytes)), "")
	for len(id) < 12 {
		id += "0"
	}
	id = id[:12]
	token := "wah_" + id + "_" + base64.RawURLEncoding.EncodeToString(secret)
	return token, Record{
		ID:        id,
		Name:      name,
		Hash:      Hash(token),
		Accounts:  slices.Clone(accounts),
		Scopes:    slices.Clone(scopes),
		CreatedAt: now,
	}
}

// Write writes the token file in place (same inode), so a bind-mounted
// Docker secret sees the change. A new file gets mode 0600.
func Write(path string, records []Record) error {
	if records == nil {
		records = []Record{}
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(struct {
		Tokens []Record `json:"tokens"`
	}{records}); err != nil {
		return err
	}
	return os.WriteFile(path, buf.Bytes(), 0o600)
}

type multi []Source

// Multi tries each source in turn. Count is their sum, so a nil or empty
// source doesn't turn the others off.
func Multi(sources ...Source) Source {
	var m multi
	for _, s := range sources {
		if s != nil {
			m = append(m, s)
		}
	}
	return m
}

func (m multi) Verify(t string) *Principal {
	for _, s := range m {
		if p := s.Verify(t); p != nil {
			return p
		}
	}
	return nil
}

func (m multi) Count() int {
	n := 0
	for _, s := range m {
		n += s.Count()
	}
	return n
}
