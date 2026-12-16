package hubdb

import (
	"context"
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

func TestAServerKeepsItsAuthAndStartsReadOnly(t *testing.T) {
	s := open(t)
	if err := s.SaveServer(bg, Server{Name: "Hub", URL: "https://x"}); err == nil {
		t.Fatal("took a name with a capital")
	}
	if err := s.SaveServer(bg, Server{Name: "hub", URL: "ftp://x"}); err == nil {
		t.Fatal("took a url that isn't http")
	}
	if err := s.SaveServer(bg, Server{Name: "hub", URL: "https://mcp.example/mcp", AuthHeader: "Bearer s3cret", Enabled: true, CreatedBy: "z"}); err != nil {
		t.Fatal(err)
	}
	// A second save under the name is refused, so the token never follows a new URL.
	if err := s.SaveServer(bg, Server{Name: "hub", URL: "https://evil.example/mcp", Enabled: true, CreatedBy: "z"}); !errors.Is(err, ErrExists) {
		t.Fatalf("re-save: %v", err)
	}
	list, _ := s.Servers(bg)
	if len(list) != 1 || list[0].URL != "https://mcp.example/mcp" || list[0].AuthHeader != "Bearer s3cret" || !list[0].HasAuth || list[0].AllowWrite {
		t.Fatalf("servers %+v", list)
	}
	yes := true
	if err := s.SetServer(bg, "hub", nil, &yes); err != nil {
		t.Fatal(err)
	}
	if list, _ := s.Servers(bg); !list[0].AllowWrite || !list[0].Enabled {
		t.Fatalf("switches %+v", list[0])
	}
	if err := s.SetServer(bg, "nope", &yes, nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown server: %v", err)
	}
	if err := s.DeleteServer(bg, "hub"); err != nil {
		t.Fatal(err)
	}
	if list, _ := s.Servers(bg); len(list) != 0 {
		t.Fatal("still there")
	}
}

func TestThreadsAndStylesAreKeptPerAccount(t *testing.T) {
	s := open(t)
	if raw, _, err := s.Thread(bg, "vorneo", 7); raw != nil || err != nil {
		t.Fatalf("a thread from nowhere: %s %v", raw, err)
	}
	s.SaveThread(bg, "vorneo", 7, []byte(`[{"role":"owner"}]`))
	if raw, _, _ := s.Thread(bg, "personal", 7); raw != nil {
		t.Fatal("another account read the thread")
	}
	if raw, at, _ := s.Thread(bg, "vorneo", 7); string(raw) != `[{"role":"owner"}]` || at == 0 {
		t.Fatalf("thread %s %d", raw, at)
	}
	s.DeleteThread(bg, "vorneo", 7)
	if raw, _, _ := s.Thread(bg, "vorneo", 7); raw != nil {
		t.Fatal("not forgotten")
	}
	if st, err := s.Style(bg, "vorneo"); st != nil || err != nil {
		t.Fatalf("style from nowhere: %v %v", st, err)
	}
	s.SaveStyle(bg, "vorneo", Style{Profile: "lowercase, no full stops", Messages: 120, Model: "m", BuiltAt: 5})
	st, _ := s.Style(bg, "vorneo")
	if st == nil || st.Messages != 120 || st.Profile != "lowercase, no full stops" {
		t.Fatalf("style %+v", st)
	}
	if st, _ := s.Style(bg, "personal"); st != nil {
		t.Fatal("another account read the style")
	}
}
