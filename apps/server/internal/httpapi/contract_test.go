package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/zakiego/wa-hub/internal/accounts"
	"github.com/zakiego/wa-hub/internal/db"
	"github.com/zakiego/wa-hub/internal/objects"
	"github.com/zakiego/wa-hub/internal/tokens"
)

const contractDir = "testdata/contract"

type golden struct {
	Request struct {
		Method  string            `json:"method"`
		Path    string            `json:"path"`
		Headers map[string]string `json:"headers"`
		Body    *string           `json:"body"`
	} `json:"request"`
	Status     int                `json:"status"`
	Headers    map[string]*string `json:"headers"`
	Body       any                `json:"body"`
	Text       *string            `json:"text"`
	BodyLength *int               `json:"bodyLength"`
	BodySha256 string             `json:"bodySha256"`
}

type fixed struct {
	Now         int64           `json:"now"`
	Account     string          `json:"account"`
	DevIdentity string          `json:"devIdentity"`
	Token       string          `json:"token"`
	Record      json.RawMessage `json:"record"`
}

func readFixed(t *testing.T) fixed {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(contractDir, "fixed.json"))
	if err != nil {
		t.Fatal(err)
	}
	var f fixed
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	return f
}

// contractApp serves a copy of the database the Node code wrote, with the
// Node app's options.
func contractApp(t *testing.T) http.Handler {
	t.Helper()
	f := readFixed(t)
	dir := t.TempDir()
	src, err := os.ReadFile(filepath.Join(contractDir, "inbox.db"))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "inbox.db")
	if err := os.WriteFile(path, src, 0o600); err != nil {
		t.Fatal(err)
	}
	d, err := db.Open(context.Background(), db.FileConfig(path), f.Account, "Vorneo")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	var rec tokens.Record
	if err := json.Unmarshal(f.Record, &rec); err != nil {
		t.Fatal(err)
	}
	h, err := New(Options{
		Accounts:    []AccountCtx{{Account: accounts.Of(f.Account, nil), DB: d, Objects: objects.NewLocal(filepath.Join(contractDir, "media-store"))}},
		Tokens:      tokens.Memory([]tokens.Record{rec}),
		DevIdentity: f.DevIdentity,
		Now:         func() int64 { return f.Now },
		Log:         func(string) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// TestContract replays every request the Node app answered and compares
// status, the listed headers and the body. A difference is a bug in the Go
// code, never a golden to regenerate.
func TestContract(t *testing.T) {
	app := contractApp(t)
	files, _ := filepath.Glob(filepath.Join(contractDir, "*.json"))
	n := 0
	for _, file := range files {
		if filepath.Base(file) == "fixed.json" {
			continue
		}
		n++
		name := strings.TrimSuffix(filepath.Base(file), ".json")
		t.Run(name, func(t *testing.T) {
			b, _ := os.ReadFile(file)
			var g golden
			if err := json.Unmarshal(b, &g); err != nil {
				t.Fatal(err)
			}
			var body io.Reader
			if g.Request.Body != nil {
				body = strings.NewReader(*g.Request.Body)
			}
			req := httptest.NewRequest(g.Request.Method, g.Request.Path, body)
			for k, v := range g.Request.Headers {
				req.Header.Set(k, v)
			}
			rec := httptest.NewRecorder()
			app.ServeHTTP(rec, req)
			res := rec.Result()
			if res.StatusCode != g.Status {
				t.Errorf("status %d, want %d: %s", res.StatusCode, g.Status, rec.Body.String())
			}
			for h, want := range g.Headers {
				got := res.Header.Get(h)
				w := ""
				if want != nil {
					w = *want
				}
				if got != w {
					t.Errorf("header %s: %q, want %q", h, got, w)
				}
			}
			raw := rec.Body.Bytes()
			switch {
			case g.Text != nil:
				if string(raw) != *g.Text {
					t.Errorf("text %q, want %q", raw, *g.Text)
				}
			case g.BodyLength != nil:
				sum := sha256.Sum256(raw)
				if len(raw) != *g.BodyLength || hex.EncodeToString(sum[:]) != g.BodySha256 {
					t.Errorf("body: %d bytes, want %d with the same sha256", len(raw), *g.BodyLength)
				}
			default:
				var got any
				if err := json.Unmarshal(raw, &got); err != nil {
					t.Fatalf("body is not JSON: %q", raw)
				}
				if !reflect.DeepEqual(got, g.Body) {
					gb, _ := json.MarshalIndent(got, "", "  ")
					wb, _ := json.MarshalIndent(g.Body, "", "  ")
					t.Errorf("body differs\n got: %s\nwant: %s", gb, wb)
				}
			}
		})
	}
	if n < 20 {
		t.Fatalf("only %d goldens", n)
	}
}
