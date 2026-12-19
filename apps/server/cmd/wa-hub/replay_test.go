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
	"github.com/zakiego/wa-hub/internal/hubdb"
	"github.com/zakiego/wa-hub/internal/store"
	w "github.com/zakiego/wa-hub/internal/watest"
)

// env is m, with DATA_DIR "." (the test's cwd) unless m names one.
func env(m map[string]string) func(string) string {
	return func(k string) string {
		if k == "DATA_DIR" && m[k] == "" {
			return "."
		}
		return m[k]
	}
}

// writeHub puts the accounts in js, the accounts.json shape, into dir/hub.db,
// as `wa-hub accounts import` does: kept in Lumbung unless an entry says not.
func writeHub(t *testing.T, dir, js string) {
	t.Helper()
	list, err := importList([]byte(js), false)
	if err != nil {
		t.Fatal(err)
	}
	hub, err := hubdb.Open(context.Background(), filepath.Join(dir, "hub.db"), nowMs)
	if err != nil {
		t.Fatal(err)
	}
	defer hub.Close()
	for _, a := range list {
		if _, err := hub.ImportAccount(context.Background(), a); err != nil {
			t.Fatal(err)
		}
	}
}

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
	writeHub(t, dir, `{"accounts":[{"id":"vorneo"}]}`)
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

// ADR 0010: an account kept in local files has its archive in a file whatever
// LUMBUNG_URL says, so lumbung:<branch> would be its live file. It is refused.
func TestReplayRefusesABranchOnALocalAccount(t *testing.T) {
	dir := t.TempDir()
	writeHub(t, dir, `{"accounts":[{"id":"shop","lumbung":false}]}`)
	vars := env(map[string]string{"ACCOUNT_ID": "shop", "DATA_DIR": dir, "LUMBUNG_URL": "http://127.0.0.1:1"})
	var out, errb bytes.Buffer
	code := runReplay(context.Background(), []string{filepath.Join(dir, "src.db"), "lumbung:fresh"}, vars, dir, &out, &errb)
	if code != 1 || !strings.Contains(errb.String(), "kept in local files") {
		t.Errorf("exit %d: %q", code, errb.String())
	}
	if _, err := os.Stat(filepath.Join(dir, "shop", "inbox.db")); err == nil {
		t.Error("the live archive was opened")
	}
}

func TestReplayNeedsLumbungURLForABranch(t *testing.T) {
	dir := t.TempDir()
	writeHub(t, dir, `{"accounts":[{"id":"vorneo"}]}`)
	var out, errb bytes.Buffer
	code := runReplay(context.Background(), []string{"lumbung:snap", filepath.Join(dir, "t.db")}, env(map[string]string{"ACCOUNT_ID": "vorneo"}), dir, &out, &errb)
	if code != 1 || !strings.Contains(errb.String(), "lumbung:snap needs LUMBUNG_URL") {
		t.Errorf("exit %d: %q", code, errb.String())
	}
}

func TestReplayBetweenFiles(t *testing.T) {
	dir := t.TempDir()
	writeHub(t, dir, `{"accounts":[{"id":"vorneo"}]}`)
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
