package tokens

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Node: "token file: is re-read when it changes, so a revoke needs no restart".
func TestFileIsReReadWhenItChanges(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tokens.json")
	aTok, a := Mint("a", []string{"vorneo"}, []string{"read"}, 1)
	bTok, b := Mint("b", []string{"personal"}, []string{"read"}, 1)
	src := File(path)
	if src.Count() != 0 {
		t.Fatal("no file, no tokens")
	}
	write := func(recs ...Record) {
		t.Helper()
		if err := Write(path, recs); err != nil {
			t.Fatal(err)
		}
		// Make sure the stamp moves even on a coarse clock.
		st, _ := os.Stat(path)
		bump := st.ModTime().Add(time.Second)
		os.Chtimes(path, bump, bump)
	}
	write(a)
	if p := src.Verify(aTok); p == nil || p.Name != "a" {
		t.Fatalf("a: %+v", p)
	}
	if src.Verify(bTok) != nil {
		t.Fatal("b is not in the file yet")
	}
	write(a, b)
	if p := src.Verify(bTok); p == nil || p.Name != "b" {
		t.Fatalf("b: %+v", p)
	}
	write(b)
	if src.Verify(aTok) != nil {
		t.Fatal("revoked")
	}
	st, _ := os.Stat(path)
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", st.Mode().Perm())
	}
}

// Node: "stores only a hash, and refuses a wrong secret for a known id".
func TestStoresOnlyAHash(t *testing.T) {
	token, rec := Mint("a", []string{"vorneo"}, []string{"read"}, 1)
	js, _ := json.Marshal(rec)
	// The secret is everything after wah_<id>_; it can hold "_" itself.
	if strings.Contains(string(js), strings.SplitN(token, "_", 3)[2]) {
		t.Fatal("the record holds the secret")
	}
	src := Memory([]Record{rec})
	last := "A"
	if strings.HasSuffix(token, "A") {
		last = "B"
	}
	if src.Verify(token[:len(token)-1]+last) != nil {
		t.Fatal("a wrong secret verified")
	}
	if src.Verify("wah_short") != nil {
		t.Fatal("a short token verified")
	}
	if p := src.Verify(token); p == nil || p.Kind != "token" || !p.CanRead("vorneo") || p.CanRead("personal") || p.Can("vorneo", "triage") {
		t.Fatalf("principal %+v", p)
	}
	if recs, err := Parse([]byte("")); err != nil || len(recs) != 0 {
		t.Fatal("empty text is no tokens")
	}
	if _, err := Parse([]byte("[]")); err == nil || !strings.Contains(err.Error(), "expected") {
		t.Fatalf("bad file: %v", err)
	}
	bad := filepath.Join(t.TempDir(), "bad.json")
	os.WriteFile(bad, []byte("[]"), 0o600)
	if _, err := File(bad).Load(); err == nil || !strings.Contains(err.Error(), "expected") {
		t.Fatalf("bad file through File: %v", err)
	}
}

func TestStarReadsEveryAccount(t *testing.T) {
	token, rec := Mint("zaki", []string{"*"}, []string{"read", "triage"}, 1)
	p := Memory([]Record{rec}).Verify(token)
	if p == nil || !p.All || !p.CanRead("anything") || !p.Can("anything", "triage") {
		t.Fatalf("%+v", p)
	}
}

func TestTokenFormat(t *testing.T) {
	for range 20 {
		token, rec := Mint("a", []string{"vorneo"}, []string{"read"}, 1)
		if !Re.MatchString(token) || len(rec.ID) != 12 || rec.Hash != Hash(token) {
			t.Fatalf("%s %+v", token, rec)
		}
	}
}

// A token minted by the Node code verifies against the record Node wrote.
func TestNodeMintedTokenVerifies(t *testing.T) {
	b, err := os.ReadFile("../httpapi/testdata/contract/fixed.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixed struct {
		Token  string          `json:"token"`
		Record json.RawMessage `json:"record"`
	}
	if err := json.Unmarshal(b, &fixed); err != nil {
		t.Fatal(err)
	}
	recs, err := Parse([]byte(`{"tokens":[` + string(fixed.Record) + `]}`))
	if err != nil {
		t.Fatal(err)
	}
	p := Memory(recs).Verify(fixed.Token)
	if p == nil || p.Name != "contract" || !p.Can("vorneo", "triage") {
		t.Fatalf("%+v", p)
	}
	// Written back by Go, the record reads the same.
	path := filepath.Join(t.TempDir(), "t.json")
	if err := Write(path, recs); err != nil {
		t.Fatal(err)
	}
	if File(path).Verify(fixed.Token) == nil {
		t.Fatal("lost in a Go rewrite")
	}
}
