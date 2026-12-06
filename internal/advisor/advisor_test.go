package advisor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/zakiego/wa-hub/internal/db"
	"github.com/zakiego/wa-hub/internal/event"
	"github.com/zakiego/wa-hub/internal/hubdb"
	"github.com/zakiego/wa-hub/internal/queries"
	"github.com/zakiego/wa-hub/internal/store"
	w "github.com/zakiego/wa-hub/internal/watest"
)

var (
	bg  = context.Background()
	now = time.Date(2026, 11, 13, 6, 0, 0, 0, time.UTC).UnixMilli()
)

// block is one content block a scripted model answer carries.
type block struct {
	text  string
	tool  string
	input any
}

// gateway is a stand-in for the model gateway: it answers each
// /v1/messages call with the next scripted answer, as a stream, and keeps
// what it was asked.
type gateway struct {
	t       *testing.T
	mu      sync.Mutex
	script  [][]block
	asked   []map[string]any
	srv     *httptest.Server
	apiKeys []string
}

func newGateway(t *testing.T, script ...[]block) *gateway {
	g := &gateway{t: t, script: script}
	g.srv = httptest.NewServer(http.HandlerFunc(g.serve))
	t.Cleanup(g.srv.Close)
	return g
}

func (g *gateway) serve(wr http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/v1/messages" {
		http.NotFound(wr, r)
		return
	}
	raw, _ := io.ReadAll(r.Body)
	var req map[string]any
	json.Unmarshal(raw, &req)
	g.mu.Lock()
	g.asked = append(g.asked, req)
	g.apiKeys = append(g.apiKeys, r.Header.Get("authorization"))
	n := len(g.asked) - 1
	g.mu.Unlock()
	if n >= len(g.script) {
		http.Error(wr, `{"type":"error","error":{"type":"invalid_request_error","message":"script ran out"}}`, 400)
		return
	}
	wr.Header().Set("content-type", "text/event-stream")
	send := func(name string, v any) {
		b, _ := json.Marshal(v)
		fmt.Fprintf(wr, "event: %s\ndata: %s\n\n", name, b)
		wr.(http.Flusher).Flush()
	}
	send("message_start", map[string]any{"type": "message_start", "message": map[string]any{
		"id": fmt.Sprintf("msg_%d", n), "type": "message", "role": "assistant", "model": "claude-opus-5-5",
		"content": []any{}, "stop_reason": nil, "stop_sequence": nil, "usage": map[string]any{"input_tokens": 10, "output_tokens": 1},
	}})
	stop := "end_turn"
	for i, b := range g.script[n] {
		if b.tool != "" {
			stop = "tool_use"
			in, _ := json.Marshal(b.input)
			send("content_block_start", map[string]any{"type": "content_block_start", "index": i, "content_block": map[string]any{"type": "tool_use", "id": fmt.Sprintf("toolu_%d_%d", n, i), "name": b.tool, "input": map[string]any{}}})
			// In two pieces, as a real stream splits it.
			half := len(in) / 2
			send("content_block_delta", map[string]any{"type": "content_block_delta", "index": i, "delta": map[string]any{"type": "input_json_delta", "partial_json": string(in[:half])}})
			send("content_block_delta", map[string]any{"type": "content_block_delta", "index": i, "delta": map[string]any{"type": "input_json_delta", "partial_json": string(in[half:])}})
		} else {
			send("content_block_start", map[string]any{"type": "content_block_start", "index": i, "content_block": map[string]any{"type": "text", "text": ""}})
			send("content_block_delta", map[string]any{"type": "content_block_delta", "index": i, "delta": map[string]any{"type": "text_delta", "text": b.text}})
		}
		send("content_block_stop", map[string]any{"type": "content_block_stop", "index": i})
	}
	send("message_delta", map[string]any{"type": "message_delta", "delta": map[string]any{"stop_reason": stop, "stop_sequence": nil}, "usage": map[string]any{"output_tokens": 20}})
	send("message_stop", map[string]any{"type": "message_stop"})
}

// request is the n-th body the gateway was sent, as text.
func (g *gateway) request(n int) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	if n >= len(g.asked) {
		g.t.Fatalf("the gateway was asked %d times, wanted request %d", len(g.asked), n)
	}
	b, _ := json.Marshal(g.asked[n])
	return string(b)
}

// memoryServer is an MCP server with one read-only tool and one that writes.
type memoryServer struct {
	srv   *httptest.Server
	mu    sync.Mutex
	calls []string
	auth  []string
}

func newMemoryServer(t *testing.T) *memoryServer {
	m := &memoryServer{}
	server := mcp.NewServer(&mcp.Implementation{Name: "memory", Version: "1.0.0"}, nil)
	schema := map[string]any{"type": "object", "properties": map[string]any{"query": map[string]any{"type": "string"}}}
	add := func(name, desc string, readOnly bool, answer string) {
		server.AddTool(&mcp.Tool{Name: name, Description: desc, InputSchema: schema, Annotations: &mcp.ToolAnnotations{ReadOnlyHint: readOnly}},
			func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				m.mu.Lock()
				m.calls = append(m.calls, name+" "+string(req.Params.Arguments))
				m.mu.Unlock()
				return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: answer}}}, nil
			})
	}
	add("search_memory", "Search what is remembered about people. Second sentence.", true, "Bu Rahmah: looking for a house under 500 juta, prefers Banjarbaru.")
	add("add_memory", "Remember a new fact.", false, "saved")
	h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true, DisableLocalhostProtection: true})
	m.srv = httptest.NewServer(http.HandlerFunc(func(wr http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		m.auth = append(m.auth, r.Header.Get("Authorization"))
		m.mu.Unlock()
		h.ServeHTTP(wr, r)
	}))
	t.Cleanup(m.srv.Close)
	return m
}

type fixture struct {
	t    *testing.T
	acc  Account
	hub  *hubdb.Store
	chat *queries.ChatItem
	svc  *Service
	gw   *gateway
}

// setup is a vorneo account with one customer chat, an older chat where the
// owner answered a similar question, and a style already learned.
func setup(t *testing.T, script ...[]block) *fixture {
	t.Helper()
	d := w.FreshDB(t, "vorneo")
	st := store.New(d, true, "all")
	other := w.Key{Chat: "6280000000777@s.whatsapp.net"}
	mine := w.Key{Chat: "6280000000777@s.whatsapp.net", FromMe: true}
	for _, m := range []w.Msg{
		w.TextFrom(other, "Rumah yang di Banjarbaru harganya berapa ya?", w.At("2026-10-01T02:00:00Z"), "Pak Udin"),
		w.Text(mine, "450 juta kak, masih bisa nego dikit", w.At("2026-10-01T02:05:00Z")),
		w.TextFrom(w.DMPN(false), "Halo kak", w.At("2026-11-13T05:00:00Z"), "Bu Rahmah"),
		w.Text(w.DMPN(true), "iya bu, ada yg bisa dibantu?", w.At("2026-11-13T05:01:00Z")),
		w.TextFrom(w.DMPN(false), "Rumah di Banjarbaru masih ada? Harganya berapa?", w.At("2026-11-13T05:30:00Z"), "Bu Rahmah"),
	} {
		if _, err := st.Ingest(bg, event.KindMessage, m.Payload(t), now); err != nil {
			t.Fatal(err)
		}
	}
	r, err := d.Get(bg, "SELECT id FROM chats WHERE jid = ?", w.CustomerPNJID)
	if err != nil || r == nil {
		t.Fatal("no chat")
	}
	chat, err := queries.GetChat(bg, d, "vorneo", db.Int(r, "id"))
	if err != nil || chat == nil {
		t.Fatal(err)
	}
	hub, err := hubdb.Open(bg, filepath.Join(t.TempDir(), "hub.db"), func() int64 { return now })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { hub.Close() })
	hub.SaveStyle(bg, "vorneo", hubdb.Style{Profile: "STYLE-GUIDE: lowercase, calls customers kak or bu.", Messages: 40, Model: "m", BuiltAt: now})
	gw := newGateway(t, script...)
	svc, err := New(Options{Hub: hub, BaseURL: gw.srv.URL, APIKey: "sk-test", Now: func() int64 { return now }})
	if err != nil {
		t.Fatal(err)
	}
	return &fixture{t: t, acc: Account{ID: "vorneo", Label: "Vorneo", Timezone: "Asia/Makassar", DB: d}, hub: hub, chat: chat, svc: svc, gw: gw}
}

func (f *fixture) run(ask string) ([]Event, error) {
	var evs []Event
	err := f.svc.Run(bg, f.acc, f.chat, ask, func(e Event) { evs = append(evs, e) })
	return evs, err
}

// types is the milestones of a run: learning, each finished tool, and the end.
func types(evs []Event) string {
	var out []string
	for _, e := range evs {
		switch e.Type {
		case "learning", "done", "error":
			out = append(out, e.Type)
		case "tool-done":
			out = append(out, e.Tool)
		}
	}
	return strings.Join(out, " ")
}

var drafts = map[string]any{"replies": []any{
	map[string]any{"label": "Kasih harga", "text": "masih ada bu, 450 juta, bisa nego dikit", "note": "Harga dari chat Pak Udin"},
	map[string]any{"label": "Ajak survei", "text": "masih bu, mau survei kapan?", "note": ""},
}}

func TestDraftsRepliesFromTheChatAndTheOwnersPastAnswers(t *testing.T) {
	f := setup(t,
		[]block{{tool: toolSuggest, input: drafts}},
		[]block{{text: "Bu Rahmah nanya stok dan harga."}},
	)
	evs, err := f.run("")
	if err != nil {
		t.Fatal(err)
	}
	if got := types(evs); got != "suggest_replies done" {
		t.Fatalf("events: %s", got)
	}
	done := evs[len(evs)-1].Turn
	if len(done.Replies) != 2 || done.Replies[0].Text != "masih ada bu, 450 juta, bisa nego dikit" || done.Text != "Bu Rahmah nanya stok dan harga." {
		t.Fatalf("turn %+v", done)
	}

	first := f.gw.request(0)
	for _, part := range []string{
		`"model":"claude-opus-5-5"`,
		`"effort":"medium"`,
		`"stream":true`,
		"STYLE-GUIDE: lowercase",                    // the learned style
		"Bu Rahmah: Rumah di Banjarbaru masih ada?", // the transcript
		"Me: iya bu, ada yg bisa dibantu?",          // the owner's own lines
		"waiting_for_my_reply",                      // what waits
		"Pak Udin (dm, Oct 2026) wrote: Rumah yang di Banjarbaru harganya berapa ya?", // a similar message elsewhere
		"I answered: 450 juta kak, masih bisa nego dikit",                             // and how the owner answered it
		`"name":"suggest_replies"`, `"name":"search_messages"`, `"name":"read_chat"`,
	} {
		if !strings.Contains(first, part) {
			t.Errorf("the first request lacks %q", part)
		}
	}
	// No server is connected, so no context tools; nothing forces a tool, and
	// thinking is left to the model (both are rejected on this model family).
	for _, part := range []string{toolFind, toolCall, `"tool_choice"`, `"budget_tokens"`, `"temperature"`} {
		if strings.Contains(first, part) {
			t.Errorf("the first request has %q", part)
		}
	}
	if f.gw.apiKeys[0] != "Bearer sk-test" {
		t.Fatalf("api key %q", f.gw.apiKeys[0])
	}
	// The drafts went back to the model as a tool result, in one user turn.
	if second := f.gw.request(1); !strings.Contains(second, `"type":"tool_result"`) || !strings.Contains(second, "Shown to the owner: 2 drafts") {
		t.Fatalf("second request: %s", second)
	}

	// The thread is kept, and the next ask replays it with a fresh brief.
	turns, _ := f.svc.Turns(bg, "vorneo", f.chat.ID)
	if len(turns) != 2 || turns[0].Role != "owner" || !turns[0].Auto || turns[1].Role != "advisor" || len(turns[1].Replies) != 2 {
		t.Fatalf("turns %+v", turns)
	}
	f.gw.script = append(f.gw.script, []block{{tool: toolSuggest, input: map[string]any{"replies": []any{map[string]any{"label": "Santai", "text": "masih bu 450 aja", "note": ""}}}}}, []block{{text: "Lebih santai."}})
	if _, err := f.run("lebih santai"); err != nil {
		t.Fatal(err)
	}
	third := f.gw.request(2)
	for _, part := range []string{"Suggest replies.", "[Drafts I offered]", "1. (Kasih harga) masih ada bu, 450 juta, bisa nego dikit", "lebih santai"} {
		if !strings.Contains(third, part) {
			t.Errorf("the follow-up lacks %q", part)
		}
	}
	if err := f.svc.Reset(bg, "vorneo", f.chat.ID); err != nil {
		t.Fatal(err)
	}
	if turns, _ := f.svc.Turns(bg, "vorneo", f.chat.ID); len(turns) != 0 {
		t.Fatal("the thread survived a reset")
	}
}

func TestLooksThingsUpBeforeDrafting(t *testing.T) {
	mem := newMemoryServer(t)
	f := setup(t,
		[]block{{text: "Cek dulu ya."}, {tool: toolSearch, input: map[string]any{"query": "Banjarbaru"}}, {tool: toolCall, input: map[string]any{"server": "memory", "tool": "search_memory", "arguments": map[string]any{"query": "Bu Rahmah"}}}},
		[]block{{tool: toolSuggest, input: drafts}},
		[]block{{text: "Dia cari di bawah 500 juta."}},
	)
	if err := f.hub.SaveServer(bg, hubdb.Server{Name: "memory", URL: mem.srv.URL, AuthHeader: "tok-123", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	evs, err := f.run("")
	if err != nil {
		t.Fatal(err)
	}
	// Words before a lookup are thinking aloud: only the last step's words are the answer.
	if got := types(evs); got != "search_messages call_context_tool suggest_replies done" {
		t.Fatalf("events: %s", got)
	}
	done := evs[len(evs)-1].Turn
	if done.Text != "Dia cari di bawah 500 juta." || fmt.Sprint(done.Looked) != "[WhatsApp: Banjarbaru memory]" {
		t.Fatalf("turn %+v", done)
	}
	first := f.gw.request(0)
	// Read-only by default: the prompt lists the read tool and not the one that writes.
	if !strings.Contains(first, "memory / search_memory: Search what is remembered about people.") || strings.Contains(first, "add_memory") {
		t.Fatalf("catalog in the first request: %s", first)
	}
	if !strings.Contains(first, "memory: 1 read-only tools") {
		t.Fatal("the catalog doesn't say read-only")
	}
	second := f.gw.request(1)
	if !strings.Contains(second, "looking for a house under 500 juta") || !strings.Contains(second, "450 juta kak") {
		t.Fatalf("the lookups didn't reach the model: %s", second)
	}
	if len(mem.calls) != 1 || !strings.Contains(mem.calls[0], "search_memory") {
		t.Fatalf("the server was called %v", mem.calls)
	}
	// A bare token is sent as a bearer token.
	if mem.auth[0] != "Bearer tok-123" {
		t.Fatalf("auth %q", mem.auth[0])
	}
}

func TestAWriteToolIsOutOfReachUntilItsServerAllowsWrites(t *testing.T) {
	mem := newMemoryServer(t)
	call := []block{{tool: toolCall, input: map[string]any{"server": "memory", "tool": "add_memory", "arguments": map[string]any{"query": "x"}}}}
	f := setup(t, call, []block{{text: "Tidak bisa."}}, call, []block{{text: "Tersimpan."}})
	f.hub.SaveServer(bg, hubdb.Server{Name: "memory", URL: mem.srv.URL, Enabled: true})
	if _, err := f.run("ingat ini"); err != nil {
		t.Fatal(err)
	}
	if len(mem.calls) != 0 {
		t.Fatalf("a write tool ran on a read-only server: %v", mem.calls)
	}
	if second := f.gw.request(1); !strings.Contains(second, `"is_error":true`) || !strings.Contains(second, "no tool") {
		t.Fatalf("the refusal didn't reach the model: %s", second)
	}
	// The owner turns writes on for this one server.
	yes := true
	f.hub.SetServer(bg, "memory", nil, &yes)
	if _, err := f.run("ingat ini"); err != nil {
		t.Fatal(err)
	}
	if len(mem.calls) != 1 || !strings.Contains(mem.calls[0], "add_memory") {
		t.Fatalf("calls %v", mem.calls)
	}
	if third := f.gw.request(2); !strings.Contains(third, "memory / add_memory") || !strings.Contains(third, "only when the owner asks") {
		t.Fatal("the catalog doesn't show the write tool once allowed")
	}
}

func TestADeadServerDoesNotStopADraft(t *testing.T) {
	f := setup(t, []block{{tool: toolSuggest, input: drafts}}, []block{{text: "Ok."}})
	f.hub.SaveServer(bg, hubdb.Server{Name: "gone", URL: "http://127.0.0.1:1/mcp", Enabled: true})
	f.hub.SaveServer(bg, hubdb.Server{Name: "off", URL: "http://127.0.0.1:1/mcp", Enabled: false})
	evs, err := f.run("")
	if err != nil {
		t.Fatal(err)
	}
	if len(evs[len(evs)-1].Turn.Replies) != 2 {
		t.Fatal("no drafts")
	}
	first := f.gw.request(0)
	if !strings.Contains(first, "gone: unreachable right now") || strings.Contains(first, "- off:") || strings.Contains(first, toolCall) {
		t.Fatalf("catalog: %s", first)
	}
}

func TestLearnsTheStyleOnFirstUse(t *testing.T) {
	f := setup(t,
		[]block{{text: "GUIDE: writes short, lowercase."}},
		[]block{{tool: toolSuggest, input: drafts}},
		[]block{{text: "Ok."}},
	)
	// A hub with no style yet.
	hub, _ := hubdb.Open(bg, filepath.Join(t.TempDir(), "hub2.db"), func() int64 { return now })
	t.Cleanup(func() { hub.Close() })
	svc, _ := New(Options{Hub: hub, BaseURL: f.gw.srv.URL, APIKey: "sk-test", Now: func() int64 { return now }})
	f.hub, f.svc = hub, svc

	// Too little sent to learn from.
	if _, err := svc.BuildStyle(bg, f.acc); !errors.Is(err, ErrTooFewMessages) {
		t.Fatalf("with 2 sent messages: %v", err)
	}
	st := store.New(f.acc.DB, true, "all")
	for i := 0; i < 40; i++ {
		m := w.Text(w.DMPN(true), fmt.Sprintf("siap kak %d", i), w.At("2026-11-12T01:00:00Z")+int64(i)*60_000)
		if _, err := st.Ingest(bg, event.KindMessage, m.Payload(t), now); err != nil {
			t.Fatal(err)
		}
	}
	evs, err := f.run("")
	if err != nil {
		t.Fatal(err)
	}
	if got := types(evs); got != "learning suggest_replies done" {
		t.Fatalf("events: %s", got)
	}
	learned, _ := hub.Style(bg, "vorneo")
	if learned == nil || learned.Profile != "GUIDE: writes short, lowercase." || learned.Messages < 40 {
		t.Fatalf("style %+v", learned)
	}
	if ask := f.gw.request(0); !strings.Contains(ask, "siap kak 39") || !strings.Contains(ask, "To Bu Rahmah (dm)") {
		t.Fatalf("the sample: %s", ask)
	}
	// The draft that follows is written with the guide just learned.
	if !strings.Contains(f.gw.request(1), "GUIDE: writes short, lowercase.") {
		t.Fatal("the new guide isn't in the draft request")
	}
}

func TestSaysWhyTheGatewayRefused(t *testing.T) {
	f := setup(t)
	bad := httptest.NewServer(http.HandlerFunc(func(wr http.ResponseWriter, r *http.Request) {
		http.Error(wr, `{"type":"error","error":{"type":"authentication_error","message":"bad key"}}`, 401)
	}))
	t.Cleanup(bad.Close)
	svc, _ := New(Options{Hub: f.hub, BaseURL: bad.URL, APIKey: "sk-bad", Now: func() int64 { return now }})
	err := svc.Run(bg, f.acc, f.chat, "", func(Event) {})
	if err == nil || !strings.Contains(err.Error(), "refused the advisor's key") {
		t.Fatalf("error: %v", err)
	}
	// A failed run leaves no half thread behind.
	if turns, _ := svc.Turns(bg, "vorneo", f.chat.ID); len(turns) != 0 {
		t.Fatalf("turns %+v", turns)
	}
}

func TestKeywordsSkipFillerWords(t *testing.T) {
	got := strings.Join(keywords("Halo kak, rumah yang di Banjarbaru masih ada? Harganya berapa ya, terima kasih", 4), " ")
	if got != "banjarbaru harganya berapa rumah" {
		t.Fatalf("keywords: %s", got)
	}
	if len(keywords("ok ya", 8)) != 0 {
		t.Fatal("keywords from nothing")
	}
}

// Review fix: even on a server with writes allowed, a tool that could reach a
// person is never handed to the model.
func TestToolsThatReachPeopleStayOutEvenWithWritesOn(t *testing.T) {
	for _, c := range []struct {
		t    Tool
		want bool
	}{
		{Tool{Name: "send_message"}, true},
		{Tool{Name: "wa-personal__send_message"}, true},
		{Tool{Name: "gmail__send-email"}, true},
		{Tool{Name: "notify"}, true},
		{Tool{Name: "add_memory", OpenWorld: true}, true},
		{Tool{Name: "add_memory"}, false},
		{Tool{Name: "set_deal_stage"}, false},
		{Tool{Name: "list_messages", ReadOnly: true}, false},
		{Tool{Name: "send_message", ReadOnly: true}, false},
	} {
		if got := reachesPeople(c.t); got != c.want {
			t.Errorf("%s (openWorld %t): got %t", c.t.Name, c.t.OpenWorld, got)
		}
	}
}
