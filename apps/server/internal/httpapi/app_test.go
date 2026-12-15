package httpapi

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zakiego/wa-hub/internal/access"
	"github.com/zakiego/wa-hub/internal/accounts"
	"github.com/zakiego/wa-hub/internal/db"
	"github.com/zakiego/wa-hub/internal/event"
	"github.com/zakiego/wa-hub/internal/objects"
	"github.com/zakiego/wa-hub/internal/store"
	"github.com/zakiego/wa-hub/internal/tokens"
	w "github.com/zakiego/wa-hub/internal/watest"
)

// NOW is 14:00 WITA.
var NOW = time.Date(2026, 11, 13, 6, 0, 0, 0, time.UTC).UnixMilli()

var bg = context.Background()

type logs struct {
	mu    sync.Mutex
	lines []string
}

func (l *logs) add(s string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, s)
}

func (l *logs) has(parts ...string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, line := range l.lines {
		ok := true
		for _, p := range parts {
			ok = ok && strings.Contains(line, p)
		}
		if ok {
			return true
		}
	}
	return false
}

type answer struct {
	status int
	header http.Header
	raw    []byte
	body   map[string]any
}

func (a answer) arr(key string) []any {
	v, _ := a.body[key].([]any)
	return v
}

func serve(h http.Handler, method, path string, headers map[string]string, body string) answer {
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, rd)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if body != "" {
		req.Header.Set("content-type", "application/json")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	a := answer{status: rec.Code, header: rec.Header(), raw: rec.Body.Bytes()}
	json.Unmarshal(a.raw, &a.body)
	return a
}

// single is one vorneo account behind one read and triage token, as
// api.test.ts sets up.
type single struct {
	t       *testing.T
	db      db.DB
	store   *store.Store
	objects objects.Store
	app     http.Handler
	token   string
	logs    *logs
}

func setup(t *testing.T, objs objects.Store, noObjects bool) *single {
	t.Helper()
	d := w.FreshDB(t, "vorneo")
	if objs == nil && !noObjects {
		objs = objects.NewLocal(t.TempDir())
	}
	token, rec := tokens.Mint("test", []string{"vorneo"}, []string{"read", "triage"}, NOW)
	l := &logs{}
	h, err := New(Options{
		Accounts: []AccountCtx{{Account: accounts.Of("vorneo", nil), DB: d, Objects: objs}},
		Tokens:   tokens.Memory([]tokens.Record{rec}),
		Now:      func() int64 { return NOW },
		Log:      l.add,
	})
	if err != nil {
		t.Fatal(err)
	}
	return &single{t: t, db: d, store: store.New(d, true, "all"), objects: objs, app: h, token: token, logs: l}
}

func (s *single) live(msgs ...w.Msg) {
	s.t.Helper()
	for _, m := range msgs {
		if _, err := s.store.Ingest(bg, event.KindMessage, m.Payload(s.t), NOW); err != nil {
			s.t.Fatal(err)
		}
	}
}

// call is api.test.ts's call(): the bearer unless one is given, x-actor when set.
func (s *single) call(method, path, actor, body string, headers ...string) answer {
	h := map[string]string{"authorization": "Bearer " + s.token}
	for i := 0; i+1 < len(headers); i += 2 {
		h[headers[i]] = headers[i+1]
	}
	if actor != "" {
		h["x-actor"] = actor
	}
	return serve(s.app, method, "/v1/accounts/vorneo"+path, h, body)
}

func (s *single) chatID() int64 {
	s.t.Helper()
	r, err := s.db.Get(bg, "SELECT id FROM chats")
	if err != nil || r == nil {
		s.t.Fatal("no chat")
	}
	return db.Int(r, "id")
}

func want(t *testing.T, what string, got, wantV any) {
	t.Helper()
	if fmt.Sprint(got) != fmt.Sprint(wantV) {
		t.Fatalf("%s: got %v, want %v", what, got, wantV)
	}
}

// Node (api.test.ts, auth): "refuses a missing or wrong bearer, and a write without an actor".
func TestRefusesMissingBearerAndActorlessWrite(t *testing.T) {
	s := setup(t, nil, false)
	want(t, "no bearer", s.call("GET", "/chats", "", "", "authorization", "").status, 401)
	r := s.call("GET", "/chats", "", "", "authorization", "Bearer nope")
	want(t, "wrong bearer", r.status, 401)
	want(t, "www-authenticate", r.header.Get("www-authenticate"), `Bearer realm="wa-hub"`)
	want(t, "good", s.call("GET", "/chats", "", "").status, 200)
	want(t, "no actor", s.call("POST", "/chats/1/notes", "", `{"body":"x"}`).status, 400)
}

// Node (api.test.ts, auth): "fails closed when no token is configured".
func TestFailsClosedWithoutTokens(t *testing.T) {
	d := w.FreshDB(t, "vorneo")
	h, _ := New(Options{Accounts: []AccountCtx{{Account: accounts.Of("vorneo", nil), DB: d}}, Tokens: tokens.Memory(nil), Now: func() int64 { return NOW }, Log: func(string) {}})
	r := serve(h, "GET", "/v1/accounts/vorneo/chats", map[string]string{"authorization": "Bearer "}, "")
	want(t, "503", r.status, 503)
	want(t, "body", r.body["error"], "no wa-hub tokens are configured")
	want(t, "livez", serve(h, "GET", "/livez", nil, "").status, 200)
}

// Node (api.test.ts): "done hides a chat, snooze hides it until it runs out, both are audited".
func TestDoneAndSnoozeAreAudited(t *testing.T) {
	s := setup(t, nil, false)
	s.live(w.Text(w.DMPN(false), "Halo", w.At("2026-11-13T01:00:00Z")))
	id := s.chatID()
	path := fmt.Sprintf("/chats/%d/state", id)
	done := s.call("POST", path, "owner@vorneo.id", `{"state":"done"}`)
	chat := done.body["chat"].(map[string]any)
	want(t, "done", chat["state"], "done")
	want(t, "done never touches the derived columns", chat["needsReply"], true)
	want(t, "hidden", len(s.call("GET", "/chats", "", "").arr("chats")), 0)

	bad := s.call("POST", path, "owner@vorneo.id", fmt.Sprintf(`{"state":"snoozed","until":%d}`, NOW-1))
	want(t, "past until", bad.status, 400)
	want(t, "far until", s.call("POST", path, "owner@vorneo.id", fmt.Sprintf(`{"state":"snoozed","until":%d}`, NOW+91*86_400_000)).status, 400)
	want(t, "bad state", s.call("POST", path, "owner@vorneo.id", `{"state":"later"}`).body["error"], "state must be open, done or snoozed")
	want(t, "not json", s.call("POST", path, "owner@vorneo.id", `not json`).status, 400)
	s.call("POST", path, "owner@vorneo.id", fmt.Sprintf(`{"state":"snoozed","until":"%d"}`, NOW+3_600_000))
	counts := s.call("GET", "/chats", "", "").body["counts"].(map[string]any)
	want(t, "snoozed", counts["snoozed"], 1)

	events := s.call("GET", fmt.Sprintf("/chats/%d", id), "", "").arr("events")
	if len(events) != 2 {
		t.Fatalf("events %v", events)
	}
	for _, e := range events {
		m := e.(map[string]any)
		want(t, "event", fmt.Sprint(m["kind"], " ", m["actor"]), "state owner@vorneo.id")
	}
	want(t, "body", events[1].(map[string]any)["body"], fmt.Sprintf(`{"from":"done","to":"snoozed","until":%d}`, NOW+3_600_000))
	want(t, "first body", events[0].(map[string]any)["body"], `{"from":"open","to":"done","until":null}`)
	if !s.logs.has("POST", "/state", "200", "token=test", "actor=owner@vorneo.id") {
		t.Fatalf("log: %v", s.logs.lines)
	}
}

// Node (api.test.ts): "notes are kept with their author".
func TestNotesKeepTheirAuthor(t *testing.T) {
	s := setup(t, nil, false)
	s.live(w.Text(w.DMPN(false), "Halo", w.At("2026-11-13T01:00:00Z")))
	path := fmt.Sprintf("/chats/%d/notes", s.chatID())
	r := s.call("POST", path, "owner@vorneo.id", `{"body":"  Survei Sabtu jam 9  "}`)
	ev := r.arr("events")[0].(map[string]any)
	want(t, "trimmed", ev["body"], "Survei Sabtu jam 9")
	want(t, "author", ev["actor"], "owner@vorneo.id")
	want(t, "blank", s.call("POST", path, "x", `{"body":" "}`).status, 400)
	want(t, "too long", s.call("POST", path, "x", `{"body":"`+strings.Repeat("😀", 2001)+`"}`).status, 400)
	want(t, "2000 emoji is 4000 units", s.call("POST", path, "x", `{"body":"`+strings.Repeat("😀", 2000)+`"}`).status, 200)
	want(t, "unknown chat", s.call("POST", "/chats/999/notes", "x", `{"body":"a"}`).status, 404)
}

var mediaKey = "media/vorneo/2026/11/" + strings.Repeat("c", 64)

func (s *single) get(path string, headers ...string) answer {
	return s.call("GET", path, "", "", headers...)
}

// Node (api.test.ts, media): "needs the bearer like every /v1 route".
func TestMediaNeedsTheBearer(t *testing.T) {
	s := setup(t, nil, false)
	want(t, "none", serve(s.app, "GET", "/v1/accounts/vorneo/media/"+mediaKey, nil, "").status, 401)
	want(t, "wrong", s.get("/media/"+mediaKey, "authorization", "Bearer nope").status, 401)
}

// Node (api.test.ts, media): "answers 404 for any key the ingest process wouldn't write".
// Node's "%E0%A4%A" is an escape Go's server refuses with 400 before any
// handler runs; "%E0%A4" (a valid escape, bad UTF-8) stands in for it.
func TestMediaRefusesKeysIngestWouldNotWrite(t *testing.T) {
	s := setup(t, nil, false)
	s.objects.Put(bg, "health/heartbeat.json", []byte("{}"), "application/json")
	for _, bad := range []string{
		"health/heartbeat.json",
		"media/vorneo/2026/11/" + strings.Repeat("C", 64),
		"media/vorneo/2026/1/" + strings.Repeat("c", 64),
		"media/vorneo/2026/11/" + strings.Repeat("c", 63),
		"media/../media/vorneo/2026/11/" + strings.Repeat("c", 64),
		"media/vorneo/2026/11/" + strings.Repeat("c", 64) + "/x",
		"media%2F..%2F..%2Fetc%2Fpasswd",
		"%E0%A4",
		"avatars/vorneo/" + strings.Repeat("d", 63),
		"avatars/vorneo/2026/11/" + strings.Repeat("d", 64),
		"avatars/../media/vorneo/" + strings.Repeat("d", 64),
		"avatar/vorneo/" + strings.Repeat("d", 64),
	} {
		r := s.get("/media/" + bad)
		if r.status != 404 {
			t.Errorf("%s: %d", bad, r.status)
		}
	}
	want(t, "a valid key with no object", s.get("/media/"+mediaKey).status, 404)
}

// Node (api.test.ts, media): "streams the object with only its four headers, and passes Range and If-None-Match".
func TestMediaStreamsWithFourHeaders(t *testing.T) {
	s := setup(t, nil, false)
	s.objects.Put(bg, mediaKey, []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}, "audio/ogg")
	full := s.get("/media/" + mediaKey)
	want(t, "status", full.status, 200)
	want(t, "type", full.header.Get("content-type"), "audio/ogg")
	want(t, "length", full.header.Get("content-length"), "10")
	var keys []string
	for k := range full.header {
		keys = append(keys, strings.ToLower(k))
	}
	slices.Sort(keys)
	want(t, "headers", strings.Join(keys, ","), "cache-control,content-length,content-type,etag")
	want(t, "cache", full.header.Get("cache-control"), "private, max-age=86400")
	want(t, "bytes", fmt.Sprint(full.raw), "[1 2 3 4 5 6 7 8 9 10]")

	part := s.get("/media/"+mediaKey, "range", "bytes=2-4")
	want(t, "206", part.status, 206)
	want(t, "range", part.header.Get("content-range"), "bytes 2-4/10")
	want(t, "part", fmt.Sprint(part.raw), "[3 4 5]")

	cached := s.get("/media/"+mediaKey, "if-none-match", full.header.Get("etag"))
	want(t, "304", cached.status, 304)
	want(t, "empty", len(cached.raw), 0)
}

// Node (api.test.ts, media): "serves a profile photo under its avatars/ key".
func TestMediaServesAvatars(t *testing.T) {
	s := setup(t, nil, false)
	key := "avatars/vorneo/" + strings.Repeat("d", 64)
	s.objects.Put(bg, key, []byte{0xff, 0xd8, 0xff}, "image/jpeg")
	r := s.get("/media/" + key)
	want(t, "status", r.status, 200)
	want(t, "type", r.header.Get("content-type"), "image/jpeg")
}

// Node (api.test.ts, media): "says so when no object store is configured".
func TestMediaWithoutAStore(t *testing.T) {
	s := setup(t, nil, true)
	want(t, "503", s.get("/media/"+mediaKey).status, 503)
}

type failingStore struct{}

func (failingStore) Label() string                                     { return "failing" }
func (failingStore) Put(context.Context, string, []byte, string) error { return nil }
func (failingStore) Get(context.Context, string, objects.GetOptions) (*objects.Response, error) {
	return &objects.Response{Status: 401, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"code":"unauthorized"}`))}, nil
}

// Node (api.test.ts, media): "hides the store's own error behind a 502".
func TestMediaHidesStoreErrors(t *testing.T) {
	s := setup(t, failingStore{}, false)
	r := s.get("/media/" + mediaKey)
	want(t, "502", r.status, 502)
	want(t, "body", r.body["error"], "the object store failed")
	if !s.logs.has("store answered 401") {
		t.Fatalf("log: %v", s.logs.lines)
	}
}

// hub is auth.test.ts's two accounts and three tokens.
type hub struct {
	t                               *testing.T
	v, p                            AccountCtx
	app                             http.Handler
	logs                            *logs
	vorneoRead, vorneoTriage, every string
}

func newHub(t *testing.T) *hub {
	t.Helper()
	h := &hub{t: t, logs: &logs{}}
	h.v = AccountCtx{Account: accounts.Of("vorneo", nil), DB: w.FreshDB(t, "vorneo"), Objects: objects.NewLocal(t.TempDir())}
	h.p = AccountCtx{Account: accounts.Of("personal", func(a *accounts.Account) { a.Policy.Media = "on-demand" }), DB: w.FreshDB(t, "personal"), Objects: objects.NewLocal(t.TempDir())}
	ingest := func(st *store.Store, m w.Msg, history bool) {
		var err error
		if history {
			for _, p := range w.HistoryPayloads(t, w.History([]w.Msg{m}, w.HistoryOpts{})) {
				_, err = st.Ingest(bg, event.KindHistory, p, NOW)
			}
		} else {
			_, err = st.Ingest(bg, event.KindMessage, m.Payload(t), NOW)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	ingest(store.New(h.v.DB, true, "all"), w.Text(w.DMPN(false), "Rumah masih ada?", w.At("2026-11-13T01:00:00Z")), false)
	ps := store.New(h.p.DB, true, "on-demand")
	ingest(ps, w.Text(w.Key{Chat: "6280000000777@s.whatsapp.net"}, "Rahasia pribadi", w.At("2026-11-13T02:00:00Z")), false)
	ingest(ps, w.Image(w.DMPN(false), "Foto", w.At("2026-11-13T02:05:00Z")), true)
	var recs []tokens.Record
	mint := func(name string, accts, scopes []string) string {
		tok, rec := tokens.Mint(name, accts, scopes, NOW)
		recs = append(recs, rec)
		return tok
	}
	h.vorneoRead = mint("vorneo-worker", []string{"vorneo"}, []string{"read"})
	h.vorneoTriage = mint("t", []string{"vorneo"}, []string{"read", "triage"})
	h.every = mint("zaki-agent", []string{"*"}, []string{"read"})
	app, err := New(Options{Accounts: []AccountCtx{h.v, h.p}, Tokens: tokens.Memory(recs), Now: func() int64 { return NOW }, Log: h.logs.add})
	if err != nil {
		t.Fatal(err)
	}
	h.app = app
	return h
}

func (h *hub) call(method, path, token, body string, headers ...string) answer {
	m := map[string]string{"authorization": "Bearer " + token}
	for i := 0; i+1 < len(headers); i += 2 {
		m[headers[i]] = headers[i+1]
	}
	return serve(h.app, method, path, m, body)
}

func firstChat(t *testing.T, a answer) int64 {
	t.Helper()
	chats := a.arr("chats")
	if len(chats) == 0 {
		t.Fatalf("no chats: %s", a.raw)
	}
	return int64(chats[0].(map[string]any)["id"].(float64))
}

// Node (auth.test.ts): "a vorneo token gets 403 on personal, on every route, and never sees its rows".
func TestVorneoTokenGets403OnPersonal(t *testing.T) {
	h := newHub(t)
	want(t, "own", h.call("GET", "/v1/accounts/vorneo/chats?tab=all", h.vorneoRead, "").status, 200)
	for _, path := range []string{
		"/v1/accounts/personal/chats?tab=all",
		"/v1/accounts/personal/chats/1",
		"/v1/accounts/personal/search?q=rahasia",
		"/v1/accounts/personal/stats",
		"/v1/accounts/personal/status",
		"/v1/accounts/personal/media/media/personal/2026/11/" + strings.Repeat("a", 64),
	} {
		r := h.call("GET", path, h.vorneoRead, "")
		if r.status != 403 || string(r.raw) != `{"error":"forbidden"}` {
			t.Errorf("%s: %d %s", path, r.status, r.raw)
		}
	}
	want(t, "fetch", h.call("POST", "/v1/accounts/personal/media/1/fetch", h.vorneoRead, "").status, 403)
	want(t, "search", len(h.call("GET", "/v1/accounts/vorneo/search?q=rahasia", h.vorneoRead, "").arr("messages")), 0)
}

// Node (auth.test.ts): "answers an account that doesn't exist exactly like one it may not read".
func TestMissingAccountLooksLikeAHiddenOne(t *testing.T) {
	h := newHub(t)
	missing := h.call("GET", "/v1/accounts/nobody/chats", h.vorneoRead, "")
	hidden := h.call("GET", "/v1/accounts/personal/chats", h.vorneoRead, "")
	want(t, "same", fmt.Sprint(missing.status, string(missing.raw)), fmt.Sprint(hidden.status, string(hidden.raw)))
	want(t, "every account learns only that it doesn't exist", h.call("GET", "/v1/accounts/nobody/chats", h.every, "").status, 404)
}

// Node (auth.test.ts): "lists only the accounts a token may read".
func TestListsOnlyReadableAccounts(t *testing.T) {
	h := newHub(t)
	mine := h.call("GET", "/v1/accounts", h.vorneoRead, "")
	accts := mine.arr("accounts")
	want(t, "ids", len(accts), 1)
	a := accts[0].(map[string]any)
	want(t, "id", a["id"], "vorneo")
	want(t, "scopes", a["scopes"], []any{"read"})
	want(t, "unanswered", a["counts"].(map[string]any)["unanswered"], 1)
	all := h.call("GET", "/v1/accounts", h.every, "").arr("accounts")
	want(t, "order", fmt.Sprintln(all[0].(map[string]any)["id"], all[1].(map[string]any)["id"]), "vorneo personal\n")
	want(t, "policy", all[1].(map[string]any)["policy"].(map[string]any)["media"], "on-demand")
}

// Node (auth.test.ts): "needs the triage scope and an x-actor to write".
func TestTriageNeedsScopeAndActor(t *testing.T) {
	h := newHub(t)
	id := firstChat(t, h.call("GET", "/v1/accounts/vorneo/chats", h.vorneoRead, ""))
	note := func(token, actor string) answer {
		var hs []string
		if actor != "" {
			hs = []string{"x-actor", actor}
		}
		return h.call("POST", fmt.Sprintf("/v1/accounts/vorneo/chats/%d/notes", id), token, `{"body":"Survei Sabtu"}`, hs...)
	}
	want(t, "read only", note(h.vorneoRead, "a@b").status, 403)
	want(t, "every account, but read only", note(h.every, "a@b").status, 403)
	want(t, "no actor", note(h.vorneoTriage, "").status, 400)
	ok := note(h.vorneoTriage, "owner@vorneo.id")
	want(t, "ok", ok.status, 200)
	want(t, "actor", ok.arr("events")[0].(map[string]any)["actor"], "owner@vorneo.id")
	if !h.logs.has("POST", "actor=owner@vorneo.id") {
		t.Fatal("the write is logged with its actor")
	}
}

// Node (auth.test.ts): "keeps external refs per chat, triage only".
func TestExternalRefsAreTriageOnly(t *testing.T) {
	h := newHub(t)
	id := firstChat(t, h.call("GET", "/v1/accounts/vorneo/chats", h.vorneoRead, ""))
	path := fmt.Sprintf("/v1/accounts/vorneo/chats/%d/refs", id)
	add := func(body, token string) answer { return h.call("POST", path, token, body, "x-actor", "worker") }
	want(t, "read only", add(`{"system":"vorneo","ref":"deal-42"}`, h.vorneoRead).status, 403)
	want(t, "bad system", add(`{"system":"Vorneo!","ref":"x"}`, h.vorneoTriage).status, 400)
	want(t, "bad url", add(`{"system":"vorneo","ref":"deal-42","url":"javascript:alert(1)"}`, h.vorneoTriage).status, 400)
	r := add(`{"system":"vorneo","ref":"deal-42","url":"https://vorneo.id/admin/deals/42"}`, h.vorneoTriage)
	ref := r.arr("refs")[0].(map[string]any)
	want(t, "ref", fmt.Sprintln(ref["system"], ref["ref"], ref["url"], ref["actor"]), "vorneo deal-42 https://vorneo.id/admin/deals/42 worker\n")
	add(`{"system":"vorneo","ref":"deal-42","url":"https://vorneo.id/d/42"}`, h.vorneoTriage)
	chat := h.call("GET", fmt.Sprintf("/v1/accounts/vorneo/chats/%d", id), h.vorneoRead, "")
	refs := chat.arr("refs")
	want(t, "one ref, updated in place", fmt.Sprintf("%d %v", len(refs), refs[0].(map[string]any)["url"]), "1 https://vorneo.id/d/42")
	if _, ok := chat.body["chat"].(map[string]any)["dealRef"]; ok {
		t.Fatal("no client columns (ADR 0006)")
	}
	del := h.call("DELETE", fmt.Sprintf("%s/%v", path, ref["id"]), h.vorneoTriage, "", "x-actor", "worker")
	want(t, "deleted", fmt.Sprint(del.status, len(del.arr("refs"))), "200 0")
	want(t, "gone", h.call("DELETE", fmt.Sprintf("%s/%v", path, ref["id"]), h.vorneoTriage, "", "x-actor", "worker").status, 404)
}

// Node (auth.test.ts): "serves only keys that name the account, and fetches on-demand media when asked".
func TestKeysNameTheAccountAndOnDemandFetch(t *testing.T) {
	h := newHub(t)
	vKey := "media/vorneo/2026/11/" + strings.Repeat("a", 64)
	h.p.Objects.Put(bg, vKey, []byte("x"), "text/plain")
	want(t, "a vorneo key in personal's bucket", h.call("GET", "/v1/accounts/personal/media/"+vKey, h.every, "").status, 404)
	row, _ := h.p.DB.Get(bg, "SELECT id, status FROM media")
	want(t, "deferred", db.Str(row, "status"), "deferred")
	id := db.Int(row, "id")
	r := h.call("POST", fmt.Sprintf("/v1/accounts/personal/media/%d/fetch", id), h.every, "")
	want(t, "fetch", string(r.raw), fmt.Sprintf(`{"id":%d,"status":"pending"}`, id))
	want(t, "missing", h.call("POST", "/v1/accounts/personal/media/999/fetch", h.every, "").status, 404)
}

// An Access setup with a real verifier over a fake certs endpoint.
type accessKit struct {
	key, other *rsa.PrivateKey
	verifier   access.Verifier
}

const (
	team = "zakiego.cloudflareaccess.com"
	aud  = "aud-tag-123"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func newAccess(t *testing.T, emails []string) *accessKit {
	key, _ := rsa.GenerateKey(rand.Reader, 2048)
	other, _ := rsa.GenerateKey(rand.Reader, 2048)
	certs := map[string]any{"keys": []map[string]any{{
		"kty": "RSA", "kid": "k1",
		"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
		"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
	}}}
	client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		rec := httptest.NewRecorder()
		json.NewEncoder(rec).Encode(certs)
		return rec.Result(), nil
	})}
	return &accessKit{key: key, other: other, verifier: access.New(access.Config{TeamDomain: team, Aud: aud, Emails: emails, HTTP: client, Now: func() int64 { return NOW }})}
}

func (k *accessKit) jwt(t *testing.T, key *rsa.PrivateKey) string {
	enc := func(v any) string {
		b, _ := json.Marshal(v)
		return base64.RawURLEncoding.EncodeToString(b)
	}
	head := enc(map[string]any{"alg": "RS256", "kid": "k1", "typ": "JWT"}) + "." +
		enc(map[string]any{"aud": []string{aud}, "iss": "https://" + team, "exp": NOW/1000 + 600, "email": "Zaki@Example.com"})
	sum := sha256.Sum256([]byte(head))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	return head + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func (h *hub) withAccess(t *testing.T, k *accessKit) http.Handler {
	app, err := New(Options{Accounts: []AccountCtx{h.v}, Tokens: tokens.Memory(nil), Access: k.verifier, Now: func() int64 { return NOW }, Log: func(string) {}})
	if err != nil {
		t.Fatal(err)
	}
	return app
}

// Node (auth.test.ts): "lets a valid identity read and triage, and attributes writes to its email".
func TestAccessIdentityReadsAndTriages(t *testing.T) {
	h := newHub(t)
	k := newAccess(t, []string{"zaki@example.com"})
	app := h.withAccess(t, k)
	jwt := k.jwt(t, k.key)
	list := serve(app, "GET", "/app/api/accounts/vorneo/chats", map[string]string{"cf-access-jwt-assertion": jwt}, "")
	want(t, "list", list.status, 200)
	id := firstChat(t, list)
	note := serve(app, "POST", fmt.Sprintf("/app/api/accounts/vorneo/chats/%d/notes", id),
		map[string]string{"cf-access-jwt-assertion": jwt, "x-actor": "spoofed"}, `{"body":"dari dashboard"}`)
	want(t, "actor", note.arr("events")[0].(map[string]any)["actor"], "zaki@example.com")
	want(t, "forged", serve(app, "GET", "/app/api/accounts", map[string]string{"cf-access-jwt-assertion": k.jwt(t, k.other)}, "").status, 401)
	want(t, "missing", serve(app, "GET", "/app/api/accounts", nil, "").status, 401)
}

// Node (auth.test.ts): "keeps a bearer token out of /app/api and an Access identity out of /v1".
func TestBearerAndAccessStayInTheirLanes(t *testing.T) {
	h := newHub(t)
	r := h.call("GET", "/app/api/accounts", h.every, "")
	want(t, "no Access configured: /app/api is off", r.status, 503)
	want(t, "message", r.body["error"], "Cloudflare Access is not configured")
	k := newAccess(t, nil)
	app := h.withAccess(t, k)
	want(t, "no tokens configured", serve(app, "GET", "/v1/accounts", map[string]string{"cf-access-jwt-assertion": k.jwt(t, k.key)}, "").status, 503)
}

// Node (auth.test.ts): "allows a dev identity only without Access".
func TestDevIdentityOnlyWithoutAccess(t *testing.T) {
	h := newHub(t)
	dev, err := New(Options{Accounts: []AccountCtx{h.v}, Tokens: tokens.Memory(nil), DevIdentity: "dev@local", Now: func() int64 { return NOW }, Log: func(string) {}})
	if err != nil {
		t.Fatal(err)
	}
	r := serve(dev, "GET", "/app/api/accounts", nil, "")
	want(t, "dev", r.status, 200)
	// The person at the dashboard may send too (ADR 0009); the account's policy decides whether anything goes.
	want(t, "scopes", r.arr("accounts")[0].(map[string]any)["scopes"], []any{"read", "triage", "send"})
	k := newAccess(t, nil)
	if _, err := New(Options{Accounts: []AccountCtx{h.v}, Tokens: tokens.Memory(nil), Access: k.verifier, DevIdentity: "dev@local", Now: func() int64 { return NOW }}); err == nil || !strings.Contains(err.Error(), "dev only") {
		t.Fatalf("both: %v", err)
	}
}

// Node (auth.test.ts): "health without a token: reports every account, with no park reason".
func TestHealthWithoutATokenHasNoParkReason(t *testing.T) {
	h := newHub(t)
	reason := "logged out: the phone unlinked this device"
	store.New(h.p.DB, true, "all").SetSocket(bg, "parked", &reason, NOW)
	r := serve(h.app, "GET", "/health", nil, "")
	want(t, "ok", r.body["ok"], false)
	if !strings.Contains(string(r.raw), `"accounts":{"vorneo":`) || !strings.Contains(string(r.raw), `},"personal":`) {
		t.Fatalf("account order: %s", r.raw)
	}
	want(t, "parked", r.body["accounts"].(map[string]any)["personal"].(map[string]any)["socket"], "parked")
	if strings.Contains(string(r.raw), "unlinked") {
		t.Fatal("park reason leaked")
	}
	want(t, "unknown", serve(h.app, "GET", "/health/nobody", nil, "").status, 404)
}

// A panic in a handler is logged and answers 500 internal error.
func TestPanicIsA500(t *testing.T) {
	s := setup(t, panicStore{}, false)
	r := s.get("/media/" + mediaKey)
	want(t, "500", fmt.Sprintln(r.status, string(r.raw)), "500 {\"error\":\"internal error\"}\n")
	if !s.logs.has("failed: boom") {
		t.Fatalf("log: %v", s.logs.lines)
	}
}

type panicStore struct{ failingStore }

func (panicStore) Get(context.Context, string, objects.GetOptions) (*objects.Response, error) {
	panic("boom")
}
