package main

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zakiego/wa-hub/internal/db"
	"github.com/zakiego/wa-hub/internal/event"
	"github.com/zakiego/wa-hub/internal/store"
	w "github.com/zakiego/wa-hub/internal/watest"
)

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestReplayRefusesBadArguments(t *testing.T) {
	for _, args := range [][]string{nil, {"a"}, {"a", "a"}, {"lumbung:x", "lumbung:x"}} {
		var out, errb bytes.Buffer
		if code := runReplay(context.Background(), args, env(nil), t.TempDir(), &out, &errb); code != 1 {
			t.Errorf("%v: exit %d", args, code)
		}
		if !strings.Contains(errb.String(), "usage: ACCOUNT_ID=<id> wa-hub replay") {
			t.Errorf("%v: %q", args, errb.String())
		}
	}
}

func TestReplayRefusesLumbungMain(t *testing.T) {
	var out, errb bytes.Buffer
	code := runReplay(context.Background(), []string{"lumbung:snap", "lumbung:main"}, env(nil), t.TempDir(), &out, &errb)
	if code != 1 || !strings.Contains(errb.String(), "refusing to replay into main") {
		t.Errorf("exit %d: %q", code, errb.String())
	}
}

// New: an empty branch would resolve to main (BRANCH unset in
// lumbung:$BRANCH). It is refused before anything is opened, on either side.
func TestReplayRefusesAnEmptyBranch(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "accounts.json"), []byte(`{"accounts":[{"id":"vorneo"}]}`), 0o644)
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits++ }))
	defer srv.Close()
	vars := env(map[string]string{"ACCOUNT_ID": "vorneo", "LUMBUNG_URL": srv.URL, "LUMBUNG_TOKEN_VORNEO": "t"})
	for _, args := range [][]string{{"lumbung:snap", "lumbung:"}, {"lumbung:", "lumbung:fresh"}} {
		var out, errb bytes.Buffer
		code := runReplay(context.Background(), args, vars, dir, &out, &errb)
		if code != 1 || !strings.Contains(errb.String(), "lumbung: needs a branch") {
			t.Errorf("%v: exit %d: %q", args, code, errb.String())
		}
	}
	if hits != 0 {
		t.Errorf("%d requests to Lumbung", hits)
	}
}

// ADR 0010: an added account's archive is a file whatever LUMBUNG_URL says,
// so lumbung:<branch> would be its live file. It is refused.
func TestReplayRefusesABranchOnAnAddedAccount(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "accounts.json"), []byte(`{"accounts":[]}`), 0o644)
	os.WriteFile(filepath.Join(dir, "accounts.added.json"), []byte(`{"accounts":[{"id":"shop"}]}`), 0o644)
	vars := env(map[string]string{"ACCOUNT_ID": "shop", "DATA_DIR": dir, "LUMBUNG_URL": "http://127.0.0.1:1"})
	var out, errb bytes.Buffer
	code := runReplay(context.Background(), []string{filepath.Join(dir, "src.db"), "lumbung:fresh"}, vars, dir, &out, &errb)
	if code != 1 || !strings.Contains(errb.String(), "added from the dashboard") {
		t.Errorf("exit %d: %q", code, errb.String())
	}
	if _, err := os.Stat(filepath.Join(dir, "shop", "inbox.db")); err == nil {
		t.Error("the live archive was opened")
	}
}

func TestReplayNeedsLumbungURLForABranch(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "accounts.json"), []byte(`{"accounts":[{"id":"vorneo"}]}`), 0o644)
	var out, errb bytes.Buffer
	code := runReplay(context.Background(), []string{"lumbung:snap", filepath.Join(dir, "t.db")}, env(map[string]string{"ACCOUNT_ID": "vorneo"}), dir, &out, &errb)
	if code != 1 || !strings.Contains(errb.String(), "lumbung:snap needs LUMBUNG_URL") {
		t.Errorf("exit %d: %q", code, errb.String())
	}
}

func TestReplayBetweenFiles(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "accounts.json"), []byte(`{"accounts":[{"id":"vorneo"}]}`), 0o644)
	srcPath := filepath.Join(dir, "src.db")
	src, err := db.Open(context.Background(), db.FileConfig(srcPath), "vorneo", "vorneo")
	if err != nil {
		t.Fatal(err)
	}
	s := store.New(src, true, "all")
	if _, err := s.Ingest(context.Background(), event.KindMessage, w.Text(w.DMPN(false), "Halo", 100).Payload(t), 1); err != nil {
		t.Fatal(err)
	}
	src.Run(context.Background(), "INSERT INTO raw_events (kind, received_at, payload) VALUES ('messages.upsert', 1, '{}')")
	src.Close()

	var out, errb bytes.Buffer
	code := runReplay(context.Background(), []string{srcPath, filepath.Join(dir, "target.db")}, env(map[string]string{"ACCOUNT_ID": "vorneo"}), dir, &out, &errb)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errb.String())
	}
	if !strings.HasPrefix(out.String(), "replayed 1 events from ") || !strings.HasSuffix(out.String(), "target.db (1 skipped: not written by the Go ingest)\n") {
		t.Errorf("got %q", out.String())
	}
}
