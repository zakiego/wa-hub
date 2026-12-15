package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/zakiego/wa-hub/internal/accounts"
	"github.com/zakiego/wa-hub/internal/advisor"
	"github.com/zakiego/wa-hub/internal/db"
	"github.com/zakiego/wa-hub/internal/hubdb"
	"github.com/zakiego/wa-hub/internal/outbox"
	"github.com/zakiego/wa-hub/internal/tokens"
	w "github.com/zakiego/wa-hub/internal/watest"
)

// sender is setup() with sending on for vorneo, a token that only reads and
// one that may send, and the dashboard reached as a dev identity.
type sender struct {
	*single
	reader, writer string
	hub            *hubdb.Store
}

func setupSend(t *testing.T, policy func(*accounts.Account)) *sender {
	t.Helper()
	s := setup(t, nil, false)
	rTok, rRec := tokens.Mint("reader", []string{"vorneo"}, []string{"read", "triage"}, NOW)
	wTok, wRec := tokens.Mint("writer", []string{"vorneo"}, []string{"read", "send"}, NOW)
	hub, err := hubdb.Open(bg, filepath.Join(t.TempDir(), "hub.db"), func() int64 { return NOW })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { hub.Close() })
	if policy == nil {
		policy = func(a *accounts.Account) { a.Policy.Send = true }
	}
	h, err := New(Options{
		Accounts:    []AccountCtx{{Account: accounts.Of("vorneo", policy), DB: s.db, Objects: s.objects}},
		Tokens:      tokens.Memory([]tokens.Record{rRec, wRec}),
		DevIdentity: "zaki@example.com",
		Hub:         hub,
		Now:         func() int64 { return NOW },
		Log:         s.logs.add,
	})
	if err != nil {
		t.Fatal(err)
	}
	s.app = h
	s.live(w.Text(w.DMPN(false), "Rumahnya masih ada?", w.At("2026-11-13T01:00:00Z")))
	return &sender{single: s, reader: rTok, writer: wTok, hub: hub}
}

func (s *sender) as(token, method, path, body string) answer {
	return serve(s.app, method, "/v1/accounts/vorneo"+path, map[string]string{"authorization": "Bearer " + token, "x-actor": "worker"}, body)
}

func (s *sender) dash(method, path, body string) answer {
	return serve(s.app, method, "/app/api"+path, nil, body)
}

func (s *sender) queued() int64 {
	r, _ := s.db.Get(bg, "SELECT count(*) AS n FROM outbox")
	return db.Int(r, "n")
}

// New (ADR 0009): a key reads until a person gives it the send scope.
func TestOnlyTheSendScopeSends(t *testing.T) {
	s := setupSend(t, nil)
	path := fmt.Sprintf("/chats/%d/messages", s.chatID())
	want(t, "a read and triage token", s.as(s.reader, "POST", path, `{"body":"Masih, kak"}`).status, 403)
	want(t, "nothing queued", s.queued(), 0)

	r := s.as(s.writer, "POST", path, `{"body":"  Masih, kak  "}`)
	want(t, "the send scope", r.status, 202)
	msg := r.body["message"].(map[string]any)
	want(t, "body", msg["body"], "Masih, kak")
	want(t, "status", msg["status"], "queued")
	want(t, "actor", msg["actor"], "worker")
	if !s.logs.has("[send]", "vorneo", "worker") {
		t.Fatal("the send isn't logged")
	}

	want(t, "no actor", serve(s.app, "POST", "/v1/accounts/vorneo"+path, map[string]string{"authorization": "Bearer " + s.writer}, `{"body":"x"}`).status, 400)
	want(t, "empty", s.as(s.writer, "POST", path, `{"body":"  "}`).status, 400)
	want(t, "not a string", s.as(s.writer, "POST", path, `{"body":12}`).status, 400)
	want(t, "too long", s.as(s.writer, "POST", path, `{"body":"`+strings.Repeat("a", outbox.MaxBody+1)+`"}`).status, 400)
	want(t, "unknown chat", s.as(s.writer, "POST", "/chats/999/messages", `{"body":"x"}`).status, 404)

	// Anyone who reads the account sees what is on its way out.
	list := s.as(s.reader, "GET", fmt.Sprintf("/chats/%d/outbox", s.chatID()), "")
	want(t, "outbox", len(list.arr("messages")), 1)

	// The dashboard's own identity may send.
	want(t, "dashboard", s.dash("POST", "/accounts/vorneo"+path, `{"body":"Dari dashboard"}`).status, 202)
	r2, _ := s.db.Get(bg, "SELECT actor FROM outbox ORDER BY id DESC LIMIT 1")
	want(t, "dashboard actor", db.Str(r2, "actor"), "zaki@example.com")
}

// New (ADR 0009): the account's policy is the outer switch.
func TestNothingSendsWhileTheAccountsPolicyIsOff(t *testing.T) {
	s := setupSend(t, func(*accounts.Account) {})
	path := fmt.Sprintf("/chats/%d/messages", s.chatID())
	r := s.as(s.writer, "POST", path, `{"body":"x"}`)
	want(t, "status", r.status, 403)
	want(t, "why", r.body["error"], "sending is off for this account")
	want(t, "dashboard too", s.dash("POST", "/accounts/vorneo"+path, `{"body":"x"}`).status, 403)
	want(t, "nothing queued", s.queued(), 0)
	acc := s.dash("GET", "/accounts", "").arr("accounts")[0].(map[string]any)
	if _, ok := acc["policy"].(map[string]any)["send"]; ok {
		t.Fatal("an account that can't send says send")
	}
}

func TestTheSendRateIsCapped(t *testing.T) {
	s := setupSend(t, nil)
	path := fmt.Sprintf("/chats/%d/messages", s.chatID())
	for i := 0; i < outbox.PerMinute; i++ {
		want(t, fmt.Sprint("send ", i), s.as(s.writer, "POST", path, `{"body":"x"}`).status, 202)
	}
	want(t, "one too many", s.as(s.writer, "POST", path, `{"body":"x"}`).status, 429)
}

// New (ADR 0009): keys made in the dashboard start read-only, gain and lose
// the send scope there, and stop working when revoked.
func TestDashboardKeysStartReadOnly(t *testing.T) {
	s := setupSend(t, nil)
	path := fmt.Sprintf("/chats/%d/messages", s.chatID())
	want(t, "no accounts", s.dash("POST", "/keys", `{"name":"x"}`).status, 400)
	want(t, "unknown account", s.dash("POST", "/keys", `{"name":"x","accounts":["nope"]}`).status, 400)
	made := s.dash("POST", "/keys", `{"name":"palui","accounts":["vorneo"]}`)
	want(t, "made", made.status, 201)
	token := made.body["token"].(string)
	key := made.body["key"].(map[string]any)
	want(t, "scopes", fmt.Sprint(key["scopes"]), "[read]")
	id := key["id"].(string)

	want(t, "reads", s.as(token, "GET", "/chats", "").status, 200)
	want(t, "can't send", s.as(token, "POST", path, `{"body":"x"}`).status, 403)
	want(t, "bad patch", s.dash("PATCH", "/keys/"+id, `{"send":"yes"}`).status, 400)
	want(t, "give send", s.dash("PATCH", "/keys/"+id, `{"send":true}`).status, 200)
	want(t, "sends", s.as(token, "POST", path, `{"body":"x"}`).status, 202)
	want(t, "take send back", s.dash("PATCH", "/keys/"+id, `{"send":false}`).status, 200)
	want(t, "can't send again", s.as(token, "POST", path, `{"body":"x"}`).status, 403)

	list := s.dash("GET", "/connections", "")
	want(t, "listed", len(list.arr("keys")), 1)
	if strings.Contains(string(list.raw), token) || strings.Contains(string(list.raw), "hash") {
		t.Fatal("the list gives the key away")
	}
	want(t, "revoke", s.dash("DELETE", "/keys/"+id, "").status, 200)
	want(t, "revoked", s.as(token, "GET", "/chats", "").status, 401)
	want(t, "revoke twice", s.dash("DELETE", "/keys/"+id, "").status, 404)

	// Tokens never reach the management routes.
	want(t, "a token on /v1", serve(s.app, "POST", "/v1/keys", map[string]string{"authorization": "Bearer " + s.writer}, `{}`).status, 404)
}

// New (ADR 0009): an MCP server the advisor reads is saved without ever
// handing its auth header back.
func TestServersNeverGiveTheirAuthBack(t *testing.T) {
	s := setupSend(t, nil)
	want(t, "bad name", s.dash("POST", "/servers", `{"name":"My Hub","url":"https://x"}`).status, 400)
	want(t, "saved", s.dash("POST", "/servers", `{"name":"hub","url":"https://mcp.example/mcp","auth":"Bearer s3cret"}`).status, 201)
	list := s.dash("GET", "/connections", "")
	srv := list.arr("servers")[0].(map[string]any)
	want(t, "has auth", srv["hasAuth"], true)
	want(t, "read-only", srv["allowWrite"], false)
	if strings.Contains(string(list.raw), "s3cret") {
		t.Fatal("the list gives the auth header away")
	}
	want(t, "allow write", s.dash("PATCH", "/servers/hub", `{"allowWrite":true}`).status, 200)
	want(t, "now writable", s.dash("GET", "/connections", "").arr("servers")[0].(map[string]any)["allowWrite"], true)
	want(t, "empty patch", s.dash("PATCH", "/servers/hub", `{}`).status, 400)
	want(t, "unknown", s.dash("PATCH", "/servers/nope", `{"enabled":false}`).status, 404)
	want(t, "removed", s.dash("DELETE", "/servers/hub", "").status, 200)
	// No advisor is configured in this app: its routes say so.
	want(t, "advisor off", s.dash("GET", fmt.Sprintf("/accounts/vorneo/chats/%d/advisor", s.chatID()), "").status, 503)
}

// New (ADR 0009): MCP is read-only by default. send_message exists only for
// a caller with the send scope on an account that allows sending.
func TestMCPSendsOnlyWithTheSendScope(t *testing.T) {
	var sendTok string
	h := newMCPHub(t, nil, func(o *Options) {
		o.Accounts[0].Account = accounts.Of("vorneo", func(a *accounts.Account) { a.Policy.Send = true })
		tok, rec := tokens.Mint("sender", []string{"*"}, []string{"read", "send"}, NOW)
		sendTok = tok
		o.Tokens = tokens.Multi(o.Tokens, tokens.Memory([]tokens.Record{rec}))
	})
	names := func(token string) []string {
		list, err := h.connect(token).ListTools(context.Background(), nil)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, tl := range list.Tools {
			out = append(out, tl.Name)
		}
		return out
	}
	if got := names(h.all); len(got) != 6 || strings.Contains(strings.Join(got, " "), "send_message") {
		t.Fatalf("a read token sees %v", got)
	}
	// Called anyway, by name: there is no such tool for this caller.
	if _, err := h.connect(h.all).CallTool(context.Background(), &mcp.CallToolParams{Name: "send_message", Arguments: map[string]any{"account": "vorneo", "chat_id": 1, "text": "x"}}); err == nil {
		t.Fatal("a read token called send_message")
	}

	s := h.connect(sendTok)
	list, _ := s.ListTools(context.Background(), nil)
	var send *mcp.Tool
	for _, tl := range list.Tools {
		if tl.Name == "send_message" {
			send = tl
		}
	}
	if send == nil || send.Annotations.ReadOnlyHint || send.Annotations.OpenWorldHint == nil || !*send.Annotations.OpenWorldHint {
		t.Fatalf("send_message for the send scope: %+v", send)
	}
	r, _ := h.v.DB.Get(bg, "SELECT id FROM chats")
	chat := db.Int(r, "id")
	out := callTool(t, s, "send_message", map[string]any{"account": "vorneo", "chat_id": chat, "text": "Masih ada, kak"})
	if out.IsError {
		t.Fatalf("send failed: %s", textOf(out))
	}
	match(t, "queued", `Queued as outbox \d+`, textOf(out))
	row, _ := h.v.DB.Get(bg, "SELECT body, actor, status FROM outbox")
	want(t, "row", fmt.Sprint(db.Str(row, "body"), "|", db.Str(row, "actor"), "|", db.Str(row, "status")), "Masih ada, kak|mcp:sender|queued")

	// personal has sending off: the scope alone isn't enough.
	pr, _ := h.p.DB.Get(bg, "SELECT id FROM chats")
	out = callTool(t, s, "send_message", map[string]any{"account": "personal", "chat_id": db.Int(pr, "id"), "text": "x"})
	if !out.IsError {
		t.Fatal("sent from an account with sending off")
	}
	pn, _ := h.p.DB.Get(bg, "SELECT count(*) AS n FROM outbox")
	want(t, "personal outbox", db.Int(pn, "n"), 0)
}

// Review fix: the Access cookie rides along with any page on the same site,
// so a dashboard write from another origin is refused.
func TestDashboardWritesRefuseOtherSites(t *testing.T) {
	s := setupSend(t, nil)
	path := fmt.Sprintf("/app/api/accounts/vorneo/chats/%d/messages", s.chatID())
	for _, h := range []map[string]string{{"sec-fetch-site": "same-site"}, {"sec-fetch-site": "cross-site"}, {"origin": "https://evil.zakiego.com"}} {
		r := serve(s.app, "POST", path, h, `{"body":"x"}`)
		want(t, fmt.Sprint("cross-site ", h), r.status, 403)
	}
	want(t, "keys from another site", serve(s.app, "POST", "/app/api/keys", map[string]string{"sec-fetch-site": "cross-site"}, `{"name":"x","accounts":["vorneo"]}`).status, 403)
	want(t, "nothing queued", s.queued(), 0)
	want(t, "same origin", serve(s.app, "POST", path, map[string]string{"sec-fetch-site": "same-origin"}, `{"body":"x"}`).status, 202)
	want(t, "reads from anywhere", serve(s.app, "GET", "/app/api/accounts", map[string]string{"sec-fetch-site": "cross-site"}, "").status, 200)
}

// Review fix: a second server under a taken name can't point the stored token at a new URL.
func TestATakenServerNameIsRefused(t *testing.T) {
	s := setupSend(t, nil)
	want(t, "first", s.dash("POST", "/servers", `{"name":"hub","url":"https://mcp.example/mcp","auth":"Bearer s3cret"}`).status, 201)
	want(t, "same name, new url", s.dash("POST", "/servers", `{"name":"hub","url":"https://evil.example/mcp"}`).status, 409)
	list, _ := s.hub.Servers(bg)
	want(t, "url kept", list[0].URL, "https://mcp.example/mcp")
}

// Review fix: a send stuck in "sending" (the ingest stopped sending) ends as interrupted when the dashboard looks.
func TestAStuckSendEndsWhenTheDashboardLooks(t *testing.T) {
	s := setupSend(t, nil)
	id := s.chatID()
	if _, err := s.db.Run(bg, `INSERT INTO outbox (account_id, chat_id, body, status, actor, created_at, updated_at) VALUES ('vorneo', ?, 'x', 'sending', 'a', ?, ?)`, id, NOW-outbox.SendingMs, NOW-outbox.SendingMs); err != nil {
		t.Fatal(err)
	}
	items := s.as(s.reader, "GET", fmt.Sprintf("/chats/%d/outbox", id), "").arr("messages")
	it := items[0].(map[string]any)
	want(t, "status", it["status"], "failed")
	want(t, "uncertain", it["uncertain"], true)
}

// The advisor's events go out as the AI SDK UI message stream, which the dashboard's useChat reads.
func TestAdvisorEventsBecomeTheAISDKStream(t *testing.T) {
	rec := httptest.NewRecorder()
	s := newEventStream(rec)
	for _, ev := range []advisor.Event{
		{Type: "learning"},
		{Type: "step-start", Step: 0},
		{Type: "delta", Step: 0, Text: "Cek dulu"},
		{Type: "tool", Step: 0, Tool: "search_messages", ToolID: "t1"},
		{Type: "tool-input", Step: 0, Tool: "search_messages", ToolID: "t1", Input: []byte(`{"query":"stok"}`)},
		{Type: "tool-done", Step: 0, Tool: "search_messages", ToolID: "t1", Output: "WhatsApp: stok"},
		{Type: "step-end", Step: 0},
		{Type: "step-start", Step: 1},
		{Type: "tool", Step: 1, Tool: "suggest_replies", ToolID: "t2"},
		{Type: "tool-input", Step: 1, Tool: "suggest_replies", ToolID: "t2", Input: []byte(`{"replies":[{"label":"Iya","text":"masih bu","note":""}]}`)},
		{Type: "tool-done", Step: 1, Tool: "suggest_replies", ToolID: "t2"},
		{Type: "step-end", Step: 1},
		{Type: "done", Turn: &advisor.Turn{Looked: []string{"WhatsApp: stok", "WhatsApp: stok"}}},
	} {
		s.send(ev)
	}
	s.close()
	want(t, "header", rec.Header().Get("x-vercel-ai-ui-message-stream"), "v1")
	var got []string
	for _, line := range strings.Split(rec.Body.String(), "\n") {
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		raw := strings.TrimPrefix(line, "data: ")
		if raw == "[DONE]" {
			got = append(got, "[DONE]")
			continue
		}
		var c map[string]any
		if err := json.Unmarshal([]byte(raw), &c); err != nil {
			t.Fatalf("not JSON: %s", raw)
		}
		k := fmt.Sprint(c["type"])
		if c["dynamic"] == true {
			k += "*"
		}
		got = append(got, k)
	}
	want(t, "chunks", strings.Join(got, " "), "start data-status start-step text-start text-delta text-end tool-input-start* tool-input-available* tool-output-available* finish-step start-step tool-input-start tool-input-available tool-output-available finish-step data-looked finish [DONE]")
	if !strings.Contains(rec.Body.String(), `"data":["WhatsApp: stok"]`) {
		t.Fatal("looked sources not deduped")
	}
}
