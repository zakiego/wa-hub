// Package hubdb is the app's own small database, DATA_DIR/hub.db: what the
// dashboard manages that belongs to no single account's archive (ADR 0009).
//
//   - The accounts (ADR 0012): which numbers wa-hub holds, where each one's
//     archive lives, and its policy. The app serves them and the ingest
//     supervisor, which shares the volume, runs a socket for each.
//   - API keys minted in the dashboard. Same format and checks as the token
//     file (internal/tokens), which keeps working beside it. A key is stored
//     hashed and shown once.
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
	"slices"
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
-- The reply advisor's tables, from before it was removed. mcp_servers held
-- auth headers, so they don't stay behind.
DROP TABLE IF EXISTS mcp_servers;
DROP TABLE IF EXISTS advisor_threads;
DROP TABLE IF EXISTS advisor_styles;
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
	if _, err := sdb.ExecContext(ctx, schema+accountsSchema); err != nil {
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
