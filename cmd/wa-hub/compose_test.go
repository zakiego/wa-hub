package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestComposeWritesAndChecks(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "accounts.json"), []byte(`{"accounts":[{"id":"vorneo"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	env := func(string) string { return "" }
	var out, errb bytes.Buffer
	if code := runCompose([]string{"--check"}, env, dir, &out, &errb); code != 1 {
		t.Fatalf("--check with no file: exit %d, want 1", code)
	}
	if code := runCompose([]string{"--port", "4899"}, env, dir, &out, &errb); code != 0 {
		t.Fatalf("write: exit %d: %s", code, errb.String())
	}
	b, err := os.ReadFile(filepath.Join(dir, "compose.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"127.0.0.1:4899:3000"`) {
		t.Fatal("port not applied")
	}
	if code := runCompose([]string{"--check", "--port", "4899"}, env, dir, &out, &errb); code != 0 {
		t.Fatalf("--check after write: exit %d", code)
	}
	if code := runCompose([]string{"--check"}, env, dir, &out, &errb); code != 1 {
		t.Fatalf("--check with another port: exit %d, want 1", code)
	}
}
