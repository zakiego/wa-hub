package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zakiego/wa-hub/internal/tokens"
)

func tokenCmd(t *testing.T, file string, args ...string) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := runToken(append(args, "--file", file), func(string) string { return "" }, func() int64 { return 1794549600000 }, &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestTokenMintListRevoke(t *testing.T) {
	file := filepath.Join(t.TempDir(), "secrets", "tokens.json")
	code, out, errOut := tokenCmd(t, file, "mint", "--name", "vorneo-worker", "--accounts", "vorneo", "--triage")
	if code != 0 {
		t.Fatalf("mint: %d %s", code, errOut)
	}
	token := strings.TrimSpace(out)
	if strings.Count(out, "\n") != 1 || !tokens.Re.MatchString(token) {
		t.Fatalf("stdout is the token alone: %q", out)
	}
	if !strings.Contains(errOut, "minted ") || !strings.Contains(errOut, "scopes read, triage") {
		t.Fatalf("stderr: %q", errOut)
	}
	st, _ := os.Stat(filepath.Dir(file))
	if st.Mode().Perm() != 0o700 {
		t.Fatalf("folder mode %v", st.Mode().Perm())
	}
	if p := tokens.File(file).Verify(token); p == nil || !p.Can("vorneo", "triage") {
		t.Fatalf("minted token: %+v", p)
	}

	if code, _, errOut := tokenCmd(t, file, "mint", "--name", "vorneo-worker", "--accounts", "vorneo"); code != 1 || !strings.Contains(errOut, "a token named vorneo-worker exists; revoke it first") {
		t.Fatalf("duplicate: %d %q", code, errOut)
	}
	if code, _, errOut := tokenCmd(t, file, "mint", "--name", "x", "--accounts", "Bad!"); code != 1 || strings.TrimSpace(errOut) != "bad account id Bad!" {
		t.Fatalf("bad id: %d %q", code, errOut)
	}
	if code, _, errOut := tokenCmd(t, file, "mint", "--accounts", "vorneo"); code != 1 || strings.TrimSpace(errOut) != "--name is required" {
		t.Fatalf("no name: %d %q", code, errOut)
	}

	code, out, _ = tokenCmd(t, file, "list")
	id := strings.Split(token, "_")[1]
	want := id + "  vorneo-worker            vorneo               read,triage  2026-11-13T06:00:00.000Z\n"
	if code != 0 || out != want {
		t.Fatalf("list:\n%q\n%q", out, want)
	}

	if code, _, errOut := tokenCmd(t, file, "revoke", "nope"); code != 1 || !strings.Contains(errOut, "no token nope in") {
		t.Fatalf("revoke unknown: %d %q", code, errOut)
	}
	if code, _, errOut := tokenCmd(t, file, "revoke", id); code != 0 || strings.TrimSpace(errOut) != "revoked "+id {
		t.Fatalf("revoke: %d %q", code, errOut)
	}
	if tokens.File(file).Verify(token) != nil {
		t.Fatal("still verifies after revoke")
	}
	if code, out, errOut := tokenCmd(t, file, "list"); code != 0 || out != "" || !strings.Contains(errOut, "no tokens in") {
		t.Fatalf("empty list: %d %q %q", code, out, errOut)
	}
	if code, _, errOut := tokenCmd(t, file, "nope"); code != 1 || !strings.Contains(errOut, "usage:") {
		t.Fatalf("usage: %d %q", code, errOut)
	}
}
