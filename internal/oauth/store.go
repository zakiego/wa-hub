package oauth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	_ "modernc.org/sqlite"
)

// Store keeps clients, pending consents, grants, codes and tokens in one
// SQLite file the app owns (DATA_DIR/oauth.db, a volume on the mini). Codes
// and tokens are kept as sha256 hex, never as themselves.
type Store struct {
	mu sync.Mutex
	db *sql.DB
}

const schema = `
CREATE TABLE IF NOT EXISTS clients (
  id            TEXT PRIMARY KEY,
  secret_hash   TEXT NOT NULL DEFAULT '',
  name          TEXT NOT NULL,
  redirect_uris TEXT NOT NULL,
  auth_method   TEXT NOT NULL,
  created_at    INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS requests (
  id             TEXT PRIMARY KEY,
  client_id      TEXT NOT NULL,
  redirect_uri   TEXT NOT NULL,
  state          TEXT NOT NULL,
  code_challenge TEXT NOT NULL,
  email          TEXT NOT NULL,
  expires_at     INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS grants (
  id           TEXT PRIMARY KEY,
  client_id    TEXT NOT NULL,
  email        TEXT NOT NULL,
  host         TEXT NOT NULL,
  accounts     TEXT NOT NULL,
  scopes       TEXT NOT NULL,
  created_at   INTEGER NOT NULL,
  last_used_at INTEGER,
  revoked_at   INTEGER
);
CREATE TABLE IF NOT EXISTS codes (
  hash           TEXT PRIMARY KEY,
  grant_id       TEXT NOT NULL,
  client_id      TEXT NOT NULL,
  redirect_uri   TEXT NOT NULL,
  code_challenge TEXT NOT NULL,
  expires_at     INTEGER NOT NULL,
  used_at        INTEGER
);
CREATE TABLE IF NOT EXISTS tokens (
  hash       TEXT PRIMARY KEY,
  grant_id   TEXT NOT NULL,
  kind       TEXT NOT NULL,
  expires_at INTEGER NOT NULL,
  revoked_at INTEGER
);
CREATE INDEX IF NOT EXISTS tokens_grant ON tokens(grant_id);
`

// Open opens (and creates) the store at path.
func Open(ctx context.Context, path string) (*Store, error) {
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
		return nil, fmt.Errorf("oauth: %s: %w", path, err)
	}
	return &Store{db: sdb}, nil
}

// Close closes the file.
func (s *Store) Close() error { return s.db.Close() }

// Client is a registered OAuth client (RFC 7591).
type Client struct {
	ID           string
	SecretHash   string
	Name         string
	RedirectURIs []string
	AuthMethod   string // none, client_secret_post or client_secret_basic
	CreatedAt    int64
}

// Grant is one consent: a client reading some accounts for one person.
type Grant struct {
	ID         string `json:"id"`
	ClientID   string `json:"-"`
	ClientName string `json:"client"`
	Email      string `json:"email"`
	// Host is where the grant's codes went, so two clients with one name
	// can be told apart.
	Host       string   `json:"host"`
	Accounts   []string `json:"accounts"`
	Scopes     []string `json:"scopes"`
	CreatedAt  int64    `json:"createdAt"`
	LastUsedAt *int64   `json:"lastUsedAt"`
	RevokedAt  *int64   `json:"-"`
}

type pending struct {
	ID            string
	ClientID      string
	RedirectURI   string
	State         string
	CodeChallenge string
	Email         string
	ExpiresAt     int64
}

type code struct {
	GrantID       string
	ClientID      string
	RedirectURI   string
	CodeChallenge string
	ExpiresAt     int64
	UsedAt        *int64
}

// token is a stored access or refresh token, with its grant and client.
type token struct {
	Hash      string
	Kind      string
	ExpiresAt int64
	RevokedAt *int64
	Grant     Grant
}

var errNotFound = errors.New("not found")

func (s *Store) addClient(ctx context.Context, c Client) error {
	uris, _ := json.Marshal(c.RedirectURIs)
	_, err := s.db.ExecContext(ctx, `INSERT INTO clients (id, secret_hash, name, redirect_uris, auth_method, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		c.ID, c.SecretHash, c.Name, string(uris), c.AuthMethod, c.CreatedAt)
	return err
}

func (s *Store) client(ctx context.Context, id string) (*Client, error) {
	var c Client
	var uris string
	err := s.db.QueryRowContext(ctx, `SELECT id, secret_hash, name, redirect_uris, auth_method, created_at FROM clients WHERE id = ?`, id).
		Scan(&c.ID, &c.SecretHash, &c.Name, &uris, &c.AuthMethod, &c.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(uris), &c.RedirectURIs); err != nil {
		return nil, err
	}
	return &c, nil
}

// prune drops clients that registered over a week ago and never got a
// grant, and the consents, codes and tokens that have expired. makeRoom
// caps the count in between. A week, because clients cache their id.
func (s *Store) prune(ctx context.Context, now int64) error {
	day := int64(24 * 60 * 60 * 1000)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, q := range []struct {
		sql string
		arg int64
	}{
		{`DELETE FROM clients WHERE created_at < ? AND id NOT IN (SELECT client_id FROM grants)`, now - 7*day},
		{`DELETE FROM requests WHERE expires_at < ?`, now},
		{`DELETE FROM codes WHERE expires_at < ?`, now - day},
		{`DELETE FROM tokens WHERE expires_at < ?`, now - day},
	} {
		if _, err := tx.ExecContext(ctx, q.sql, q.arg); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// makeRoom keeps at most max clients by dropping the oldest ones that never
// got a grant. It reports false when every client holds a grant.
func (s *Store) makeRoom(ctx context.Context, max int) (bool, error) {
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM clients`).Scan(&n); err != nil {
		return false, err
	}
	if n < max {
		return true, nil
	}
	res, err := s.db.ExecContext(ctx, `DELETE FROM clients WHERE id IN (
  SELECT id FROM clients WHERE id NOT IN (SELECT client_id FROM grants) ORDER BY created_at LIMIT ?)`, n-max+1)
	if err != nil {
		return false, err
	}
	gone, _ := res.RowsAffected()
	return gone >= int64(n-max+1), nil
}

func (s *Store) addPending(ctx context.Context, p pending) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO requests (id, client_id, redirect_uri, state, code_challenge, email, expires_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		p.ID, p.ClientID, p.RedirectURI, p.State, p.CodeChallenge, p.Email, p.ExpiresAt)
	return err
}

// takePending reads a consent request and deletes it, so it answers once.
func (s *Store) takePending(ctx context.Context, id string) (*pending, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var p pending
	err := s.db.QueryRowContext(ctx, `SELECT id, client_id, redirect_uri, state, code_challenge, email, expires_at FROM requests WHERE id = ?`, id).
		Scan(&p.ID, &p.ClientID, &p.RedirectURI, &p.State, &p.CodeChallenge, &p.Email, &p.ExpiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound
	}
	if err != nil {
		return nil, err
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM requests WHERE id = ?`, id); err != nil {
		return nil, err
	}
	return &p, nil
}

func (s *Store) addGrant(ctx context.Context, g Grant, codeHash string, c code) error {
	accs, _ := json.Marshal(g.Accounts)
	scopes, _ := json.Marshal(g.Scopes)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO grants (id, client_id, email, host, accounts, scopes, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		g.ID, g.ClientID, g.Email, g.Host, string(accs), string(scopes), g.CreatedAt); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO codes (hash, grant_id, client_id, redirect_uri, code_challenge, expires_at) VALUES (?, ?, ?, ?, ?, ?)`,
		codeHash, g.ID, c.ClientID, c.RedirectURI, c.CodeChallenge, c.ExpiresAt); err != nil {
		return err
	}
	return tx.Commit()
}

// useCode returns a code as it was, and marks it used when ok accepts it.
// A code ok refuses stays unused, so a stranger holding it can't burn it.
func (s *Store) useCode(ctx context.Context, hash string, now int64, ok func(*code) bool) (*code, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var c code
	var used sql.NullInt64
	err := s.db.QueryRowContext(ctx, `SELECT grant_id, client_id, redirect_uri, code_challenge, expires_at, used_at FROM codes WHERE hash = ?`, hash).
		Scan(&c.GrantID, &c.ClientID, &c.RedirectURI, &c.CodeChallenge, &c.ExpiresAt, &used)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound
	}
	if err != nil {
		return nil, err
	}
	if used.Valid {
		c.UsedAt = &used.Int64
		return &c, nil
	}
	if !ok(&c) {
		return &c, nil
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE codes SET used_at = ? WHERE hash = ?`, now, hash); err != nil {
		return nil, err
	}
	return &c, nil
}

func (s *Store) addTokens(ctx context.Context, grantID string, pairs ...token) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, t := range pairs {
		if _, err := tx.ExecContext(ctx, `INSERT INTO tokens (hash, grant_id, kind, expires_at) VALUES (?, ?, ?, ?)`, t.Hash, grantID, t.Kind, t.ExpiresAt); err != nil {
			return err
		}
	}
	return tx.Commit()
}

const grantCols = `g.id, g.client_id, c.name, g.email, g.host, g.accounts, g.scopes, g.created_at, g.last_used_at, g.revoked_at`

func scanGrant(sc interface{ Scan(...any) error }, extra ...any) (Grant, error) {
	var g Grant
	var accs, scopes string
	var last, revoked sql.NullInt64
	dest := append([]any{&g.ID, &g.ClientID, &g.ClientName, &g.Email, &g.Host, &accs, &scopes, &g.CreatedAt, &last, &revoked}, extra...)
	if err := sc.Scan(dest...); err != nil {
		return g, err
	}
	if err := json.Unmarshal([]byte(accs), &g.Accounts); err != nil {
		return g, err
	}
	if err := json.Unmarshal([]byte(scopes), &g.Scopes); err != nil {
		return g, err
	}
	if last.Valid {
		g.LastUsedAt = &last.Int64
	}
	if revoked.Valid {
		g.RevokedAt = &revoked.Int64
	}
	return g, nil
}

func (s *Store) token(ctx context.Context, hash string) (*token, error) {
	var t token
	var revoked sql.NullInt64
	row := s.db.QueryRowContext(ctx, `SELECT `+grantCols+`, t.hash, t.kind, t.expires_at, t.revoked_at
FROM tokens t JOIN grants g ON g.id = t.grant_id JOIN clients c ON c.id = g.client_id WHERE t.hash = ?`, hash)
	g, err := scanGrant(row, &t.Hash, &t.Kind, &t.ExpiresAt, &revoked)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound
	}
	if err != nil {
		return nil, err
	}
	t.Grant = g
	if revoked.Valid {
		t.RevokedAt = &revoked.Int64
	}
	return &t, nil
}

// rotate revokes a refresh token and stores its successors in one
// transaction. It reports false when the token was already revoked, so two
// refreshes racing with one token can't both win.
func (s *Store) rotate(ctx context.Context, old string, grantID string, now int64, next ...token) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE tokens SET revoked_at = ? WHERE hash = ? AND revoked_at IS NULL`, now, old)
	if err != nil {
		return false, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return false, nil
	}
	for _, t := range next {
		if _, err := tx.ExecContext(ctx, `INSERT INTO tokens (hash, grant_id, kind, expires_at) VALUES (?, ?, ?, ?)`, t.Hash, grantID, t.Kind, t.ExpiresAt); err != nil {
			return false, err
		}
	}
	return true, tx.Commit()
}

// revokeToken revokes one token, and reports whether this call did it.
func (s *Store) revokeToken(ctx context.Context, hash string, now int64) (bool, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE tokens SET revoked_at = ? WHERE hash = ? AND revoked_at IS NULL`, now, hash)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// RevokeGrant ends a grant and every token it issued.
func (s *Store) RevokeGrant(ctx context.Context, id string, now int64) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE grants SET revoked_at = ? WHERE id = ? AND revoked_at IS NULL`, now, id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	if _, err := tx.ExecContext(ctx, `UPDATE tokens SET revoked_at = ? WHERE grant_id = ? AND revoked_at IS NULL`, now, id); err != nil {
		return false, err
	}
	return n == 1, tx.Commit()
}

// SetGrantScopes replaces the scopes of a grant in force. It takes effect on
// the grant's next request: Verify reads the grant each time.
func (s *Store) SetGrantScopes(ctx context.Context, id string, scopes []string) (bool, error) {
	b, err := json.Marshal(scopes)
	if err != nil {
		return false, err
	}
	res, err := s.db.ExecContext(ctx, `UPDATE grants SET scopes = ? WHERE id = ? AND revoked_at IS NULL`, string(b), id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

func (s *Store) touchGrant(ctx context.Context, id string, now int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE grants SET last_used_at = ? WHERE id = ?`, now, id)
	return err
}

// Grants lists the grants still in force: not revoked, with a refresh token
// that has not expired. Newest first.
func (s *Store) Grants(ctx context.Context, now int64) ([]Grant, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+grantCols+` FROM grants g JOIN clients c ON c.id = g.client_id
WHERE g.revoked_at IS NULL AND EXISTS (
  SELECT 1 FROM tokens t WHERE t.grant_id = g.id AND t.kind = 'refresh' AND t.revoked_at IS NULL AND t.expires_at > ?)
ORDER BY g.created_at DESC`, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Grant{}
	for rows.Next() {
		g, err := scanGrant(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// secret is n random bytes as base64url.
func secret(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// randomID is a short random hex id.
func randomID() string {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

func hash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}
