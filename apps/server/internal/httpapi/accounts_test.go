package httpapi

import (
	"context"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zakiego/wa-hub/internal/accounts"
	"github.com/zakiego/wa-hub/internal/db"
	"github.com/zakiego/wa-hub/internal/store"
	"github.com/zakiego/wa-hub/internal/tokens"
	w "github.com/zakiego/wa-hub/internal/watest"
)

type addSetup struct {
	t      *testing.T
	app    http.Handler
	set    *AccountSet
	added  *accounts.AddedFile
	vorneo db.DB
	token  string
	logs   *logs
	// onDisk are ids HasData reports, as data left by a removed account.
	onDisk map[string]bool
}

// newAddSetup is vorneo from accounts.json behind the dashboard, with adding
// accounts on: an added-accounts file and archives in a temp folder.
func newAddSetup(t *testing.T) *addSetup {
	t.Helper()
	dir := t.TempDir()
	v := w.FreshDB(t, "vorneo")
	token, rec := tokens.Mint("test", []string{"*"}, []string{"read", "triage", "send"}, NOW)
	s := &addSetup{t: t, vorneo: v, token: token, logs: &logs{}, onDisk: map[string]bool{}}
	s.set = NewAccountSet([]AccountCtx{{Account: accounts.Of("vorneo", nil), DB: v}})
	s.added = accounts.NewAddedFile(filepath.Join(dir, "accounts.added.json"))
	h, err := New(Options{
		Set:     s.set,
		Added:   s.added,
		Tokens:  tokens.Memory([]tokens.Record{rec}),
		HasData: func(id string) bool { return s.onDisk[id] },
		OpenAccount: func(ctx context.Context, a accounts.Account) (AccountCtx, error) {
			d, err := db.Open(ctx, db.FileConfig(filepath.Join(dir, a.ID, "inbox.db")), a.ID, a.Label)
			if err != nil {
				return AccountCtx{}, err
			}
			t.Cleanup(func() { d.Close() })
			return AccountCtx{Account: a, DB: d}, nil
		},
		CloseDelay:  1,
		DevIdentity: "zaki@example.com",
		Now:         func() int64 { return NOW },
		Log:         s.logs.add,
	})
	if err != nil {
		t.Fatal(err)
	}
	s.app = h
	return s
}

func (s *addSetup) dash(method, path, body string, headers ...string) answer {
	h := map[string]string{"sec-fetch-site": "same-origin"}
	for i := 0; i+1 < len(headers); i += 2 {
		h[headers[i]] = headers[i+1]
	}
	return serve(s.app, method, "/app/api/accounts"+path, h, body)
}

func (s *addSetup) add(body string) answer {
	s.t.Helper()
	return s.dash("POST", "", body)
}

func (s *addSetup) mustAdd(body string) map[string]any {
	s.t.Helper()
	r := s.add(body)
	if r.status != 201 {
		s.t.Fatalf("add %s: %d %s", body, r.status, r.raw)
	}
	return r.body["account"].(map[string]any)
}

func (s *addSetup) fileIDs() []string {
	s.t.Helper()
	list, err := s.added.Load()
	if err != nil {
		s.t.Fatal(err)
	}
	var ids []string
	for _, a := range list {
		ids = append(ids, a.ID)
	}
	return ids
}

func listed(a answer) map[string]map[string]any {
	out := map[string]map[string]any{}
	for _, x := range a.arr("accounts") {
		m := x.(map[string]any)
		out[m["id"].(string)] = m
	}
	return out
}

func TestAddAccountIsDashboardOnly(t *testing.T) {
	s := newAddSetup(t)
	bearer := map[string]string{"authorization": "Bearer " + s.token, "x-actor": "bot"}
	want(t, "POST over /v1", serve(s.app, "POST", "/v1/accounts", bearer, `{"label":"Toko"}`).status, 404)
	want(t, "cross-site", s.dash("POST", "", `{"label":"Toko"}`, "sec-fetch-site", "cross-site").status, 403)
	want(t, "foreign origin", serve(s.app, "POST", "/app/api/accounts", map[string]string{"origin": "https://evil.example"}, `{"label":"Toko"}`).status, 403)
	if ids := s.fileIDs(); len(ids) != 0 {
		t.Fatalf("an account was added: %v", ids)
	}
	s.mustAdd(`{"label":"Toko"}`)
	want(t, "DELETE over /v1", serve(s.app, "DELETE", "/v1/accounts/toko", bearer, "").status, 404)
	want(t, "cross-site DELETE", s.dash("DELETE", "/toko", "", "sec-fetch-site", "same-site").status, 403)
	if s.set.Get("toko") == nil {
		t.Fatal("a refused DELETE removed the account")
	}

	// Without the added file (no dashboard identity, or tests) both say so.
	plain, err := New(Options{Accounts: []AccountCtx{{Account: accounts.Of("vorneo", nil), DB: s.vorneo}}, DevIdentity: "zaki@example.com", Now: func() int64 { return NOW }, Log: s.logs.add})
	if err != nil {
		t.Fatal(err)
	}
	r := serve(plain, "POST", "/app/api/accounts", map[string]string{"sec-fetch-site": "same-origin"}, `{"label":"Toko"}`)
	want(t, "off", r.status, 503)
	want(t, "off code", r.body["code"], "not_configured")
}

func TestAddAccount(t *testing.T) {
	s := newAddSetup(t)
	acc := s.mustAdd(`{"label":"  Toko Banjar  "}`)
	want(t, "id", acc["id"], "toko-banjar")
	want(t, "label", acc["label"], "Toko Banjar")
	want(t, "added", acc["added"], true)
	p := acc["policy"].(map[string]any)
	want(t, "media", p["media"], "on-demand")
	want(t, "groups", p["groups"], true)
	want(t, "send", p["send"], true)
	want(t, "timezone", p["timezone"], "Asia/Makassar")
	if _, ok := p["advisor"]; ok {
		t.Error("advisor is on by default")
	}
	// No socket has run yet, and there is no number: it can be paired at once.
	h := acc["health"].(map[string]any)
	want(t, "socket", h["socket"], "parked")
	if !s.logs.has("[accounts] zaki@example.com added toko-banjar") {
		t.Errorf("logs %v", s.logs.lines)
	}

	// The file holds it, as an account wa-hub-ingest can load, with the
	// defaults spelled out.
	want(t, "file", strings.Join(s.fileIDs(), ","), "toko-banjar")
	list, _ := s.added.Load()
	a := list[0]
	if !a.Added || a.Policy.Media != accounts.MediaOnDemand || strings.Join(a.Policy.Skip, ",") != "video" || !a.Policy.Send || a.Policy.Advisor {
		t.Errorf("saved %+v", a)
	}

	// The list has it, marked; vorneo answers as before, with no added key.
	all := listed(s.dash("GET", "", ""))
	want(t, "listed added", all["toko-banjar"]["added"], true)
	if _, ok := all["vorneo"]["added"]; ok {
		t.Error("vorneo carries added")
	}
	// Every route serves it at once.
	want(t, "status", s.dash("GET", "/toko-banjar/status", "").status, 200)
	want(t, "chats", s.dash("GET", "/toko-banjar/chats", "").status, 200)

	// The policy the body names wins.
	acc = s.mustAdd(`{"label":"Kantor","policy":{"send":false,"advisor":true,"media":"all","groups":false,"timezone":"Asia/Jakarta"}}`)
	p = acc["policy"].(map[string]any)
	want(t, "media all", p["media"], "all")
	want(t, "groups off", p["groups"], false)
	want(t, "zone", p["timezone"], "Asia/Jakarta")
	if _, ok := p["send"]; ok {
		t.Error("send stayed on")
	}
	got := s.set.Get("kantor").Account
	if !got.Policy.Advisor || got.Policy.Send {
		t.Errorf("kantor policy %+v", got.Policy)
	}
}

func TestAddAccountPicksAFreeID(t *testing.T) {
	s := newAddSetup(t)
	want(t, "first", s.mustAdd(`{"label":"Toko"}`)["id"], "toko")
	want(t, "second", s.mustAdd(`{"label":"toko"}`)["id"], "toko-2")
	want(t, "third", s.mustAdd(`{"label":"TOKO!"}`)["id"], "toko-3")
	// A file account's id is taken the same way.
	want(t, "vorneo", s.mustAdd(`{"label":"Vorneo"}`)["id"], "vorneo-2")
	// A label with nothing to slug.
	want(t, "no latin", s.mustAdd(`{"label":"日本"}`)["id"], "account")
	// Data a removed account left on disk is skipped by a slug...
	s.onDisk["gudang"] = true
	want(t, "left data", s.mustAdd(`{"label":"Gudang"}`)["id"], "gudang-2")
	// ...but naming the id brings it back.
	s.onDisk["arsip"] = true
	want(t, "named", s.mustAdd(`{"label":"Arsip","id":"arsip"}`)["id"], "arsip")
}

func TestAddAccountRefusals(t *testing.T) {
	s := newAddSetup(t)
	s.mustAdd(`{"label":"Toko"}`)
	cases := []struct {
		body   string
		status int
		code   string
	}{
		{`{}`, 400, "invalid_label"},
		{`{"label":"   "}`, 400, "invalid_label"},
		{`{"label":7}`, 400, "invalid_label"},
		{`{"label":"` + strings.Repeat("a", 65) + `"}`, 400, "invalid_label"},
		{`{"label":"two\nlines"}`, 400, "invalid_label"},
		{`{"label":"X","id":"Bad"}`, 400, "invalid_id"},
		{`{"label":"X","id":"a_b"}`, 400, "invalid_id"},
		{`{"label":"X","id":7}`, 400, "invalid_id"},
		{`{"label":"X","id":"added"}`, 400, "invalid_id"},
		{`{"label":"X","id":"vorneo"}`, 409, "id_taken"},
		{`{"label":"X","id":"toko"}`, 409, "id_taken"},
		{`{"label":"X","policy":"all"}`, 400, "invalid_policy"},
		{`{"label":"X","policy":{"media":"some"}}`, 400, "invalid_policy"},
		{`{"label":"X","policy":{"send":"yes"}}`, 400, "invalid_policy"},
		{`{"label":"X","policy":{"timezone":"Mars/Olympus"}}`, 400, "invalid_policy"},
	}
	for _, c := range cases {
		r := s.add(c.body)
		if r.status != c.status || r.body["code"] != c.code {
			t.Errorf("%s: %d %s, want %d %s", c.body, r.status, r.raw, c.status, c.code)
		}
		if msg, _ := r.body["error"].(string); msg == "" {
			t.Errorf("%s: no message", c.body)
		}
	}
	want(t, "unknown timezone message", s.add(`{"label":"X","policy":{"timezone":"Mars/Olympus"}}`).body["error"], "unknown timezone Mars/Olympus")
	want(t, "text/plain", serve(s.app, "POST", "/app/api/accounts", map[string]string{"sec-fetch-site": "same-origin", "content-type": "text/plain"}, "").status, 415)
	want(t, "file untouched", strings.Join(s.fileIDs(), ","), "toko")
}

func TestPairANewAccount(t *testing.T) {
	s := newAddSetup(t)
	s.mustAdd(`{"label":"Toko"}`)
	r := s.dash("POST", "/toko/pair", `{"phone":"0851-0000-1111"}`)
	want(t, "pair", r.status, 201)
	want(t, "phone", r.body["pair"].(map[string]any)["phone"], "6285100001111")

	// A number a file account holds is refused for a new one, and the other
	// way round.
	if err := store.New(s.vorneo, true, "all").SetMe(bg, "6285100002222@s.whatsapp.net", ""); err != nil {
		t.Fatal(err)
	}
	s.mustAdd(`{"label":"Cabang"}`)
	want(t, "in use", s.dash("POST", "/cabang/pair", `{"phone":"6285100002222"}`).body["code"], "number_in_use")
	want(t, "being paired", s.dash("POST", "/cabang/pair", `{"phone":"6285100001111"}`).body["code"], "number_in_use")
}

func TestRemoveAccount(t *testing.T) {
	s := newAddSetup(t)
	s.mustAdd(`{"label":"Toko"}`)
	s.mustAdd(`{"label":"Kantor"}`)

	r := s.dash("DELETE", "/vorneo", "")
	want(t, "file account", r.status, 409)
	want(t, "file account code", r.body["code"], "not_removable")
	r = s.dash("DELETE", "/nope", "")
	want(t, "unknown", r.status, 404)
	want(t, "unknown code", r.body["code"], "not_found")

	r = s.dash("DELETE", "/toko", "")
	want(t, "remove", r.status, 200)
	want(t, "ok", r.body["ok"], true)
	if !s.logs.has("[accounts] zaki@example.com removed toko") {
		t.Errorf("logs %v", s.logs.lines)
	}
	want(t, "file", strings.Join(s.fileIDs(), ","), "kantor")
	if _, ok := listed(s.dash("GET", "", ""))["toko"]; ok {
		t.Error("still listed")
	}
	want(t, "routes gone", s.dash("GET", "/toko/status", "").status, 404)
	want(t, "twice", s.dash("DELETE", "/toko", "").status, 404)

	// The last one may go too.
	want(t, "last added", s.dash("DELETE", "/kantor", "").status, 200)
	if ids := s.fileIDs(); len(ids) != 0 {
		t.Errorf("file %v", ids)
	}
}
