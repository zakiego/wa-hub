package hubdb

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"testing"

	"github.com/zakiego/wa-hub/internal/tokens"
)

var bg = context.Background()

func open(t *testing.T) *Store {
	t.Helper()
	clock := int64(1_700_000_000_000)
	s, err := Open(bg, filepath.Join(t.TempDir(), "hub.db"), func() int64 { clock += 1000; return clock })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestAKeyOnlyReadsUntilAPersonSaysOtherwise(t *testing.T) {
	s := open(t)
	if s.Count() != 0 {
		t.Fatal("keys in a new file")
	}
	token, key, err := s.CreateKey(bg, "vorneo-worker", []string{"vorneo"}, nil, "zaki@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(key.Scopes, []string{tokens.ScopeRead}) {
		t.Fatalf("a new key has %v", key.Scopes)
	}
	p := s.Verify(token)
	if p == nil || p.Name != "vorneo-worker" || !p.CanRead("vorneo") || p.CanRead("personal") || p.Can("vorneo", tokens.ScopeSend) {
		t.Fatalf("principal %+v", p)
	}
	if s.Verify(token+"x") != nil || s.Verify("wah_aaaaaaaaaaaa_"+token[17:]) != nil || s.Verify("nope") != nil {
		t.Fatal("a wrong token verified")
	}
	if err := s.SetKeyScopes(bg, key.ID, []string{tokens.ScopeSend, "admin"}); err != nil {
		t.Fatal(err)
	}
	// Unknown scopes are dropped; read stays whatever is asked.
	if p := s.Verify(token); !slices.Equal(p.Scopes, []string{tokens.ScopeRead, tokens.ScopeSend}) {
		t.Fatalf("scopes %v", p.Scopes)
	}
	keys, _ := s.Keys(bg)
	if len(keys) != 1 || keys[0].LastUsedAt == nil || keys[0].CreatedBy != "zaki@example.com" {
		t.Fatalf("keys %+v", keys)
	}
	if err := s.RevokeKey(bg, key.ID); err != nil {
		t.Fatal(err)
	}
	if s.Verify(token) != nil || s.Count() != 0 {
		t.Fatal("a revoked key still works")
	}
	if err := s.RevokeKey(bg, key.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("revoke twice: %v", err)
	}
}

func TestAStarKeyReadsEveryAccount(t *testing.T) {
	s := open(t)
	token, _, _ := s.CreateKey(bg, "zaki", []string{"*"}, []string{tokens.ScopeTriage}, "z")
	p := s.Verify(token)
	if p == nil || !p.All || !p.Can("anything", tokens.ScopeTriage) {
		t.Fatalf("principal %+v", p)
	}
}

// The reply advisor's tables, auth headers included, are dropped on open.
func TestTheAdvisorTablesAreDropped(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hub.db")
	old, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.Exec(`CREATE TABLE mcp_servers (name TEXT PRIMARY KEY, auth_header TEXT);
INSERT INTO mcp_servers VALUES ('hub', 'Bearer s3cret');
CREATE TABLE advisor_threads (account TEXT);
CREATE TABLE advisor_styles (account TEXT);`); err != nil {
		t.Fatal(err)
	}
	old.Close()
	s, err := Open(bg, path, func() int64 { return 1 })
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var n int
	if err := s.db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE name IN ('mcp_servers', 'advisor_threads', 'advisor_styles')`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("%d advisor tables left (%v)", n, err)
	}
}
