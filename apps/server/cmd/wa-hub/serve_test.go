package main

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// serve starts on a free port against a temp DATA_DIR, answers /livez, and
// stops cleanly when its context ends.
func TestServeEndToEnd(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "data"), 0o700)
	writeHub(t, filepath.Join(dir, "data"), `{"accounts":[{"id":"vorneo","label":"Vorneo","database":"vorneo-wa","bucket":"vorneo-wa-media"}]}`)
	// An account made from the dashboard before hub.db held them moves in.
	os.WriteFile(filepath.Join(dir, "data", "accounts.added.json"), []byte(`{"accounts":[{"id":"shop","label":"Shop"}]}`), 0o600)
	web := filepath.Join(dir, "dist")
	os.MkdirAll(web, 0o700)
	os.WriteFile(filepath.Join(web, "index.html"), []byte(`<div id="root"></div>`), 0o600)
	env := map[string]string{
		"DATA_DIR":            filepath.Join(dir, "data"),
		"WA_HUB_TOKENS":       filepath.Join(dir, "tokens.json"),
		"WA_HUB_DEV_IDENTITY": "dev@example.com",
		"WA_HUB_WEB_DIR":      web,
		"HOST":                "127.0.0.1",
	}
	addrs := make(chan string, 1)
	listen := func(network, _ string) (net.Listener, error) {
		ln, err := net.Listen(network, "127.0.0.1:0")
		if err == nil {
			addrs <- ln.Addr().String()
		}
		return ln, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	out := &syncBuf{}
	code := make(chan int, 1)
	go func() {
		code <- runServe(ctx, serveEnv{getenv: func(k string) string { return env[k] }, cwd: dir, out: out, listen: listen})
	}()
	var addr string
	select {
	case addr = <-addrs:
	case c := <-code:
		t.Fatalf("serve exited %d: %s", c, out.String())
	case <-time.After(10 * time.Second):
		t.Fatal("serve did not start")
	}
	get := func(path string) (int, string) {
		t.Helper()
		var res *http.Response
		var err error
		for range 50 {
			if res, err = http.Get("http://" + addr + path); err == nil {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	if status, body := get("/livez"); status != 200 || body != "ok" {
		t.Fatalf("livez: %d %q", status, body)
	}
	if status, body := get("/app/"); status != 200 || strings.Count(body, `<div id="root">`) != 1 {
		t.Fatalf("dashboard: %d %q", status, body)
	}
	if status, _ := get("/app/api/accounts"); status != 200 {
		t.Fatalf("dev identity: %d", status)
	}
	_, port, _ := net.SplitHostPort(addr)
	if runHealthcheck(func(k string) string { return map[string]string{"PORT": port}[k] }, &http.Client{Timeout: time.Second}) != 0 {
		t.Fatal("healthcheck")
	}
	cancel()
	select {
	case c := <-code:
		if c != 0 {
			t.Fatalf("exit %d", c)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("serve did not stop")
	}
	if _, err := os.Stat(filepath.Join(dir, "data", "accounts.added.json.imported")); err != nil {
		t.Errorf("added file not renamed: %v", err)
	}
	logs := out.String()
	for _, want := range []string{
		"[app] listening on 127.0.0.1:",
		"[app] vorneo: database " + filepath.Join(dir, "data", "vorneo", "inbox.db") + "; media local " + filepath.Join(dir, "data", "vorneo", "media-store"),
		"[app] shop: database " + filepath.Join(dir, "data", "shop", "inbox.db"),
		"[app] shop: moved from " + filepath.Join(dir, "data", "accounts.added.json") + " into hub.db",
		"[app] tokens: none; access: dev identity",
		"[app] dashboard: " + web,
		"[api] GET /app/api/accounts 200 access=dev@example.com",
	} {
		if !strings.Contains(logs, want) {
			t.Errorf("log lacks %q:\n%s", want, logs)
		}
	}
}

func TestServePortAndHealthcheckFailure(t *testing.T) {
	for in, want := range map[string]int{"": 3000, "0": 3000, "abc": 3000, "4829": 4829, " 8080 ": 8080} {
		if got := servePort(func(string) string { return in }); got != want {
			t.Errorf("PORT %q: %d", in, got)
		}
	}
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	port := strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
	ln.Close()
	if runHealthcheck(func(string) string { return port }, &http.Client{Timeout: time.Second}) != 1 {
		t.Fatal("nothing listening is unhealthy")
	}
}
