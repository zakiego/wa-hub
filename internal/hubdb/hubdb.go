// Package hubdb is the app's own small database, DATA_DIR/hub.db: what the
// dashboard manages that belongs to no single account's archive (ADR 0009).
//
//   - API keys minted in the dashboard. Same format and checks as the token
//     file (internal/tokens), which keeps working beside it. A key is stored
//     hashed and shown once.
//   - MCP servers the reply advisor may read for context, each with its
//     auth header. The header is kept as given, since it has to be sent, and
//     is never handed back by the API.
//   - The advisor's thread per chat and the writing style it learned per
//     account. Both are derived from an account's messages, so every row is
//     keyed by account and read only for a caller that holds it.
//
// It never goes to Lumbung: like oauth.db, it lives in the app's volume.
package hubdb

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	_ "modernc.org/sqlite" // the "sqlite" driver

	"github.com/zakiego/wa-hub/internal/tokens"
)

const schema = `
CREATE TABLE IF NOT EXISTS api_keys (
  id           TEXT PRIMARY KEY,
  name         TEXT NOT NULL,
  hash         TEXT NOT NULL,
  accounts     TEXT NOT NULL,
  scopes       TEXT NOT NULL,
  created_by   TEXT NOT NULL,
  created_at   INTEGER NOT NULL,
  last_used_at INTEGER,
  revoked_at   INTEGER
);
CREATE TABLE IF NOT EXISTS mcp_servers (
  name        TEXT PRIMARY KEY,
  url         TEXT NOT NULL,
  auth_header TEXT,
  enabled     INTEGER NOT NULL DEFAULT 1,
  allow_write INTEGER NOT NULL DEFAULT 0,
  created_by  TEXT NOT NULL,
  created_at  INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS advisor_threads (
  account    TEXT NOT NULL,
  chat_id    INTEGER NOT NULL,
  turns      TEXT NOT NULL,
  updated_at INTEGER NOT NULL,
  PRIMARY KEY (account, chat_id)
);
CREATE TABLE IF NOT EXISTS advisor_styles (
  account  TEXT PRIMARY KEY,
  profile  TEXT NOT NULL,
  messages INTEGER NOT NULL,
  model    TEXT NOT NULL,
  built_at INTEGER NOT NULL
);
`

// Store is hub.db.
type Store struct {
	db  *sql.DB
	now func() int64
}

// Open opens (and creates) the store at path. now is the clock in epoch ms.
func Open(ctx context.Context, path string, now func() int64) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	dsn := "file:" + path + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)"
	sdb, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	sdb.SetMaxOpenConns(1)
	if _, err := sdb.ExecContext(ctx, schema); err != nil {
		sdb.Close()
		return nil, fmt.Errorf("hubdb: %s: %w", path, err)
	}
	return &Store{db: sdb, now: now}, nil
}

// Close closes the file.
func (s *Store) Close() error { return s.db.Close() }

// ErrNotFound is a row that isn't there.
var ErrNotFound = errors.New("not found")

/* ----------------------------------------------------------------- API keys */

// Key is one API key as the dashboard lists it: never the key itself.
type Key struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Accounts   []string `json:"accounts"`
	Scopes     []string `json:"scopes"`
	CreatedBy  string   `json:"createdBy"`
	CreatedAt  int64    `json:"createdAt"`
	LastUsedAt *int64   `json:"lastUsedAt"`
}

// KeyScopes is every scope a key may hold, in the order they are stored.
var KeyScopes = []string{tokens.ScopeRead, tokens.ScopeTriage, tokens.ScopeSend}

// normalScopes keeps the known scopes of want, in KeyScopes order, and
// always read: a key that can't read can't do anything else either.
func normalScopes(want []string) []string {
	out := []string{tokens.ScopeRead}
	for _, sc := range KeyScopes[1:] {
		if slices.Contains(want, sc) {
			out = append(out, sc)
		}
	}
	return out
}

// CreateKey mints a key. The token is returned once; only its hash is kept.
func (s *Store) CreateKey(ctx context.Context, name string, accounts, scopes []string, by string) (string, Key, error) {
	token, rec := tokens.Mint(name, accounts, normalScopes(scopes), s.now())
	accs, _ := json.Marshal(rec.Accounts)
	scs, _ := json.Marshal(rec.Scopes)
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO api_keys (id, name, hash, accounts, scopes, created_by, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		rec.ID, rec.Name, rec.Hash, string(accs), string(scs), by, rec.CreatedAt); err != nil {
		return "", Key{}, err
	}
	return token, Key{ID: rec.ID, Name: rec.Name, Accounts: rec.Accounts, Scopes: rec.Scopes, CreatedBy: by, CreatedAt: rec.CreatedAt}, nil
}

// Keys is every key in force, newest first.
func (s *Store) Keys(ctx context.Context) ([]Key, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, name, accounts, scopes, created_by, created_at, last_used_at FROM api_keys WHERE revoked_at IS NULL ORDER BY created_at DESC, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Key{}
	for rows.Next() {
		var k Key
		var accs, scs string
		var last sql.NullInt64
		if err := rows.Scan(&k.ID, &k.Name, &accs, &scs, &k.CreatedBy, &k.CreatedAt, &last); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(accs), &k.Accounts); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(scs), &k.Scopes); err != nil {
			return nil, err
		}
		if last.Valid {
			k.LastUsedAt = &last.Int64
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// SetKeyScopes replaces a key's scopes. Read always stays.
func (s *Store) SetKeyScopes(ctx context.Context, id string, scopes []string) error {
	scs, _ := json.Marshal(normalScopes(scopes))
	return changed(s.db.ExecContext(ctx, `UPDATE api_keys SET scopes = ? WHERE id = ? AND revoked_at IS NULL`, string(scs), id))
}

// RevokeKey ends a key.
func (s *Store) RevokeKey(ctx context.Context, id string) error {
	return changed(s.db.ExecContext(ctx, `UPDATE api_keys SET revoked_at = ? WHERE id = ? AND revoked_at IS NULL`, s.now(), id))
}

func changed(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// Verify checks a token against the keys in force. It is a tokens.Source.
func (s *Store) Verify(token string) *tokens.Principal {
	m := tokens.Re.FindStringSubmatch(token)
	if m == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var name, storedHash, accs, scs string
	var last sql.NullInt64
	err := s.db.QueryRowContext(ctx,
		`SELECT name, hash, accounts, scopes, last_used_at FROM api_keys WHERE id = ? AND revoked_at IS NULL`, m[1]).
		Scan(&name, &storedHash, &accs, &scs, &last)
	if err != nil {
		return nil
	}
	got, _ := hex.DecodeString(tokens.Hash(token))
	want, err := hex.DecodeString(storedHash)
	if err != nil || len(got) != len(want) || subtle.ConstantTimeCompare(got, want) != 1 {
		return nil
	}
	p := &tokens.Principal{Kind: "token", Name: name, Scopes: []string{}}
	var accounts []string
	if json.Unmarshal([]byte(accs), &accounts) != nil || json.Unmarshal([]byte(scs), &p.Scopes) != nil {
		return nil
	}
	if slices.Contains(accounts, "*") {
		p.All = true
	} else {
		p.Accounts = accounts
	}
	if now := s.now(); !last.Valid || now-last.Int64 > 60_000 {
		_, _ = s.db.ExecContext(ctx, `UPDATE api_keys SET last_used_at = ? WHERE id = ?`, now, m[1])
	}
	return p
}

// Count is how many keys are in force; 0 when the file can't be read.
func (s *Store) Count() int {
	var n int
	_ = s.db.QueryRow(`SELECT count(*) FROM api_keys WHERE revoked_at IS NULL`).Scan(&n)
	return n
}

/* -------------------------------------------------------------- MCP servers */

// Server is one MCP server the advisor may read.
type Server struct {
	Name string `json:"name"`
	URL  string `json:"url"`
	// AuthHeader is the Authorization value to send. Never serialized.
	AuthHeader string `json:"-"`
	HasAuth    bool   `json:"hasAuth"`
	Enabled    bool   `json:"enabled"`
	// AllowWrite hands the model the server's tools that change things too.
	// Off, it gets only the ones the server marks read-only.
	AllowWrite bool   `json:"allowWrite"`
	CreatedBy  string `json:"createdBy"`
	CreatedAt  int64  `json:"createdAt"`
}

// ServerNameRe is what a server may be called: it prefixes its tools' names.
var ServerNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,30}$`)

// ErrExists is a new row whose name is taken.
var ErrExists = errors.New("the name is taken")

// SaveServer adds a server. A name that's taken is refused, so a stored
// token never goes to a URL the person who saved it didn't pick.
func (s *Store) SaveServer(ctx context.Context, v Server) error {
	if !ServerNameRe.MatchString(v.Name) {
		return errors.New("name: use lowercase letters, digits and dashes")
	}
	if !strings.HasPrefix(v.URL, "https://") && !strings.HasPrefix(v.URL, "http://") {
		return errors.New("url: must start with https://")
	}
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO mcp_servers (name, url, auth_header, enabled, allow_write, created_by, created_at)
     VALUES (?, ?, NULLIF(?, ''), ?, ?, ?, ?)
     ON CONFLICT (name) DO NOTHING`,
		v.Name, v.URL, v.AuthHeader, v.Enabled, v.AllowWrite, v.CreatedBy, s.now())
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrExists
	}
	return nil
}

// SetServer flips a server's switches; nil leaves one as it is.
func (s *Store) SetServer(ctx context.Context, name string, enabled, allowWrite *bool) error {
	return changed(s.db.ExecContext(ctx,
		`UPDATE mcp_servers SET enabled = COALESCE(?, enabled), allow_write = COALESCE(?, allow_write) WHERE name = ?`,
		enabled, allowWrite, name))
}

// DeleteServer removes a server and its auth header.
func (s *Store) DeleteServer(ctx context.Context, name string) error {
	return changed(s.db.ExecContext(ctx, `DELETE FROM mcp_servers WHERE name = ?`, name))
}

// Servers is every server, by name.
func (s *Store) Servers(ctx context.Context) ([]Server, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT name, url, COALESCE(auth_header, ''), enabled, allow_write, created_by, created_at FROM mcp_servers ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Server{}
	for rows.Next() {
		var v Server
		if err := rows.Scan(&v.Name, &v.URL, &v.AuthHeader, &v.Enabled, &v.AllowWrite, &v.CreatedBy, &v.CreatedAt); err != nil {
			return nil, err
		}
		v.HasAuth = v.AuthHeader != ""
		out = append(out, v)
	}
	return out, rows.Err()
}

/* ------------------------------------------------------------------ advisor */

// Thread is the advisor's conversation about one chat: turns is its JSON, as
// internal/advisor wrote it.
func (s *Store) Thread(ctx context.Context, account string, chatID int64) (json.RawMessage, int64, error) {
	var turns string
	var at int64
	err := s.db.QueryRowContext(ctx, `SELECT turns, updated_at FROM advisor_threads WHERE account = ? AND chat_id = ?`, account, chatID).Scan(&turns, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, 0, nil
	}
	return json.RawMessage(turns), at, err
}

// SaveThread replaces the chat's thread.
func (s *Store) SaveThread(ctx context.Context, account string, chatID int64, turns json.RawMessage) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO advisor_threads (account, chat_id, turns, updated_at) VALUES (?, ?, ?, ?)
     ON CONFLICT (account, chat_id) DO UPDATE SET turns = excluded.turns, updated_at = excluded.updated_at`,
		account, chatID, string(turns), s.now())
	return err
}

// DeleteThread forgets the chat's thread.
func (s *Store) DeleteThread(ctx context.Context, account string, chatID int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM advisor_threads WHERE account = ? AND chat_id = ?`, account, chatID)
	return err
}

// Style is what the advisor learned about how an account's owner writes.
type Style struct {
	Profile string `json:"profile"`
	// Messages is how many of the owner's messages it was learned from.
	Messages int    `json:"messages"`
	Model    string `json:"model"`
	BuiltAt  int64  `json:"builtAt"`
}

// Style is the account's style, nil when none was learned yet.
func (s *Store) Style(ctx context.Context, account string) (*Style, error) {
	var st Style
	err := s.db.QueryRowContext(ctx, `SELECT profile, messages, model, built_at FROM advisor_styles WHERE account = ?`, account).
		Scan(&st.Profile, &st.Messages, &st.Model, &st.BuiltAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &st, nil
}

// SaveStyle replaces the account's style.
func (s *Store) SaveStyle(ctx context.Context, account string, st Style) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO advisor_styles (account, profile, messages, model, built_at) VALUES (?, ?, ?, ?, ?)
     ON CONFLICT (account) DO UPDATE SET profile = excluded.profile, messages = excluded.messages, model = excluded.model, built_at = excluded.built_at`,
		account, st.Profile, st.Messages, st.Model, st.BuiltAt)
	return err
}
