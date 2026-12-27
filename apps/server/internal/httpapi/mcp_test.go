package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/zakiego/wa-hub/internal/accounts"
	"github.com/zakiego/wa-hub/internal/db"
	"github.com/zakiego/wa-hub/internal/event"
	"github.com/zakiego/wa-hub/internal/jsstr"
	"github.com/zakiego/wa-hub/internal/mcpserver"
	"github.com/zakiego/wa-hub/internal/objects"
	"github.com/zakiego/wa-hub/internal/reader"
	"github.com/zakiego/wa-hub/internal/store"
	"github.com/zakiego/wa-hub/internal/tokens"
	w "github.com/zakiego/wa-hub/internal/watest"
)

type bearerRT struct {
	token string
	base  http.RoundTripper
}

func (b bearerRT) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("authorization", "Bearer "+b.token)
	return b.base.RoundTrip(r)
}

// mcpHub is mcp.test.ts's hub: vorneo (media all, transcription id) and
// personal (on-demand), served over a real HTTP server.
type mcpHub struct {
	t               *testing.T
	v, p            AccountCtx
	srv             *httptest.Server
	vorneoOnly, all string
}

func newMCPHub(t *testing.T, rd reader.Reader, mods ...func(*Options)) *mcpHub {
	t.Helper()
	h := &mcpHub{t: t}
	h.v = AccountCtx{Account: accounts.Of("vorneo", func(a *accounts.Account) {
		lang := "id"
		a.Policy.Media, a.Policy.Transcription = "all", &lang
	}), DB: w.FreshDB(t, "vorneo"), Objects: objects.NewLocal(t.TempDir())}
	h.p = AccountCtx{Account: accounts.Of("personal", func(a *accounts.Account) { a.Policy.Media = "on-demand" }), DB: w.FreshDB(t, "personal"), Objects: objects.NewLocal(t.TempDir())}
	vs := store.New(h.v.DB, true, "all")
	for _, m := range []w.Msg{
		w.TextFrom(w.DMPN(false), "Rumah di Banjarbaru masih ada?", w.At("2026-11-13T01:00:00Z"), "Bu Rahmah"),
		w.Image(w.DMPN(false), "Foto depan", w.At("2026-11-13T01:02:00Z")),
		w.Voice(w.DMPN(false), w.At("2026-11-13T01:03:00Z")),
	} {
		if _, err := vs.Ingest(bg, event.KindMessage, m.Payload(t), NOW); err != nil {
			t.Fatal(err)
		}
	}
	friend := w.Key{Chat: "6280000000777@s.whatsapp.net"}
	ps := store.New(h.p.DB, true, "on-demand")
	for _, p := range w.HistoryPayloads(t, w.History([]w.Msg{
		w.TextFrom(friend, "Rahasia pribadi", w.At("2026-11-13T02:00:00Z"), "Teman"),
		w.Image(friend, "", w.At("2026-11-13T02:01:00Z")),
	}, w.HistoryOpts{})) {
		if _, err := ps.Ingest(bg, event.KindHistory, p, NOW); err != nil {
			t.Fatal(err)
		}
	}
	var recs []tokens.Record
	tok, rec := tokens.Mint("vorneo-worker", []string{"vorneo"}, []string{"read"}, NOW)
	h.vorneoOnly, recs = tok, append(recs, rec)
	tok, rec = tokens.Mint("zaki", []string{"*"}, []string{"read", "triage"}, NOW)
	h.all, recs = tok, append(recs, rec)
	o := Options{Accounts: []AccountCtx{h.v, h.p}, Tokens: tokens.Memory(recs), Reader: rd, Now: func() int64 { return NOW }, Log: func(string) {}}
	for _, m := range mods {
		m(&o)
	}
	app, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	h.srv = httptest.NewServer(app)
	t.Cleanup(h.srv.Close)
	return h
}

func (h *mcpHub) connect(token string) *mcp.ClientSession {
	h.t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1.0.0"}, nil)
	s, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint:             h.srv.URL + "/mcp",
		HTTPClient:           &http.Client{Transport: bearerRT{token, http.DefaultTransport}},
		DisableStandaloneSSE: true,
		MaxRetries:           -1,
	}, nil)
	if err != nil {
		h.t.Fatalf("connect: %v", err)
	}
	h.t.Cleanup(func() { s.Close() })
	return s
}

func callTool(t *testing.T, s *mcp.ClientSession, name string, args map[string]any) *mcp.CallToolResult {
	t.Helper()
	if args == nil {
		args = map[string]any{}
	}
	r, err := s.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return r
}

// int64Of reads a number out of structured content. go-sdk 1.9 decodes
// numbers as json.Number so large ids keep their precision.
func int64Of(t *testing.T, v any) int64 {
	t.Helper()
	n, ok := v.(json.Number)
	if !ok {
		t.Fatalf("not a number: %#v", v)
	}
	i, err := n.Int64()
	if err != nil {
		t.Fatalf("not an integer: %v", err)
	}
	return i
}

func textOf(r *mcp.CallToolResult) string {
	var parts []string
	for _, c := range r.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			parts = append(parts, tc.Text)
		}
	}
	return strings.Join(parts, "\n")
}

func match(t *testing.T, what, re, s string) {
	t.Helper()
	if !regexp.MustCompile(re).MatchString(s) {
		t.Fatalf("%s: %q does not match %s", what, s, re)
	}
}

// Node (mcp.test.ts): "needs a token".
func TestMCPNeedsAToken(t *testing.T) {
	h := newMCPHub(t, nil)
	res, err := http.Post(h.srv.URL+"/mcp", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 401 || !strings.Contains(res.Header.Get("www-authenticate"), "Bearer") {
		t.Fatalf("%d %q", res.StatusCode, res.Header.Get("www-authenticate"))
	}
}

// Node (mcp.test.ts): "offers the six read-only tools, each marked read-only",
// and get_media_link since.
func TestMCPOffersOnlyReadOnlyTools(t *testing.T) {
	h := newMCPHub(t, nil)
	s := h.connect(h.all)
	list, err := s.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tl := range list.Tools {
		names = append(names, tl.Name)
		if !tl.Annotations.ReadOnlyHint || tl.Annotations.DestructiveHint == nil || *tl.Annotations.DestructiveHint {
			t.Errorf("%s: not marked read-only", tl.Name)
		}
		if tl.Annotations.IdempotentHint == strings.HasPrefix(tl.Name, "get_media") || tl.Annotations.OpenWorldHint == nil || *tl.Annotations.OpenWorldHint {
			t.Errorf("%s: idempotent or open world", tl.Name)
		}
		sch := tl.InputSchema.(map[string]any)
		if sch["additionalProperties"] != false {
			t.Errorf("%s: not strict", tl.Name)
		}
		if tl.Name != "list_accounts" {
			req, _ := sch["required"].([]any)
			if !slices.Contains(req, any("account")) {
				t.Errorf("%s takes account", tl.Name)
			}
		}
	}
	slices.Sort(names)
	want(t, "names", strings.Join(names, ","), "get_chat,get_media,get_media_link,get_stats,list_accounts,list_chats,search_messages")
	r := callTool(t, s, "list_chats", map[string]any{"account": "vorneo", "extra": 1})
	if !r.IsError {
		t.Fatal("an unknown argument is refused")
	}
	if r := callTool(t, s, "list_chats", map[string]any{"account": "vorneo", "limit": 101}); !r.IsError {
		t.Fatal("limit over 100 is refused")
	}
}

// Node (mcp.test.ts): "a vorneo token sees only vorneo, and personal reads like an unknown account".
func TestMCPVorneoTokenSeesOnlyVorneo(t *testing.T) {
	h := newMCPHub(t, nil)
	s := h.connect(h.vorneoOnly)
	accts := textOf(callTool(t, s, "list_accounts", nil))
	match(t, "vorneo", "vorneo", accts)
	if strings.Contains(accts, "personal") {
		t.Fatal(accts)
	}
	for _, c := range []struct {
		tool string
		args map[string]any
	}{
		{"list_chats", map[string]any{"account": "personal", "tab": "all"}},
		{"get_chat", map[string]any{"account": "personal", "chat_id": 1}},
		{"search_messages", map[string]any{"account": "personal", "query": "rahasia"}},
		{"get_media", map[string]any{"account": "personal", "message_id": 1}},
		{"get_media_link", map[string]any{"account": "personal", "message_id": 1}},
		{"get_stats", map[string]any{"account": "personal"}},
	} {
		r := callTool(t, s, c.tool, c.args)
		if !r.IsError {
			t.Errorf("%s: not an error", c.tool)
		}
		match(t, c.tool, `No account "personal" for this token`, textOf(r))
	}
	nobody := textOf(callTool(t, s, "list_chats", map[string]any{"account": "nobody"}))
	personal := textOf(callTool(t, s, "list_chats", map[string]any{"account": "personal"}))
	want(t, "unknown reads like hidden", nobody, strings.Replace(personal, "personal", "nobody", 1))
	if strings.Contains(textOf(callTool(t, s, "search_messages", map[string]any{"account": "vorneo", "query": "rahasia"})), "Rahasia") {
		t.Fatal("personal's message in vorneo's search")
	}
}

// Node (mcp.test.ts): "lists, reads and searches a chat, with ids the next tool takes".
func TestMCPListsReadsAndSearches(t *testing.T) {
	h := newMCPHub(t, nil)
	s := h.connect(h.all)
	list := textOf(callTool(t, s, "list_chats", map[string]any{"account": "vorneo"}))
	m := regexp.MustCompile(`\[chat (\d+)\]`).FindStringSubmatch(list)
	if m == nil {
		t.Fatal(list)
	}
	chatID := m[1]
	match(t, "number", `\(\+6280000000101\)`, list)
	r := callTool(t, s, "list_chats", map[string]any{"account": "vorneo"})
	sc, ok := r.StructuredContent.(map[string]any)
	if !ok {
		t.Fatalf("no structured content: %#v", r.StructuredContent)
	}
	chats, _ := sc["chats"].([]any)
	if len(chats) == 0 || sc["tab"] != "unanswered" || sc["account"] != "vorneo" {
		t.Fatalf("%#v", sc)
	}
	first := chats[0].(map[string]any)
	if fmt.Sprint(first["id"]) != chatID || first["awaitingSince"] == nil || first["kind"] != "dm" || first["preview"] == "" {
		t.Fatalf("%#v", first)
	}
	later := callTool(t, s, "list_chats", map[string]any{"account": "vorneo", "since": int64Of(t, first["awaitingSince"]) + 1})
	if left, _ := later.StructuredContent.(map[string]any)["chats"].([]any); len(left) >= len(chats) {
		t.Fatalf("since keeps only later waits: %d of %d", len(left), len(chats))
	}
	match(t, "times in WITA", `waiting since 2026-11-13 09:00`, list)
	var id int
	fmt.Sscan(chatID, &id)
	chat := textOf(callTool(t, s, "get_chat", map[string]any{"account": "vorneo", "chat_id": id}))
	match(t, "text", `Rumah di Banjarbaru masih ada\?`, chat)
	match(t, "image", `\[image, pending\] Foto depan`, chat)
	hits := textOf(callTool(t, s, "search_messages", map[string]any{"account": "vorneo", "query": "banjar"}))
	match(t, "hit ids", `\[chat `+chatID+`, message \d+\]`, hits)
	match(t, "marks", `\*\*Banjarbaru\*\*`, hits)
	if !callTool(t, s, "get_chat", map[string]any{"account": "vorneo", "chat_id": 9999}).IsError {
		t.Fatal("a missing chat is an error")
	}
	stats := textOf(callTool(t, s, "get_stats", map[string]any{"account": "vorneo", "days": 7}))
	match(t, "stats", `In 3, out 0`, stats)
	match(t, "table", "day        in  out  new  median\n2026-11-13   3    0    1  -", stats)
}

// Node (mcp.test.ts): "returns an image inline, and asks for an on-demand file before it can".
func TestMCPImageInlineAndOnDemand(t *testing.T) {
	h := newMCPHub(t, nil)
	s := h.connect(h.all)
	img, _ := h.v.DB.Get(bg, "SELECT id, message_id FROM media WHERE kind = 'image'")
	k := objects.MediaKey("vorneo", NOW, strings.Repeat("e", 64))
	h.v.Objects.Put(bg, k, []byte{0x89, 0x50, 0x4e, 0x47}, "image/png")
	h.v.DB.Run(bg, "UPDATE media SET status = 'stored', object_key = ?, mime = 'image/png' WHERE id = ?", k, db.Int(img, "id"))
	r := callTool(t, s, "get_media", map[string]any{"account": "vorneo", "message_id": db.Int(img, "message_id")})
	if len(r.Content) != 2 {
		t.Fatalf("%+v", r.Content)
	}
	if _, ok := r.Content[0].(*mcp.TextContent); !ok {
		t.Fatal("text first")
	}
	ic, ok := r.Content[1].(*mcp.ImageContent)
	if !ok || ic.MIMEType != "image/png" || string(ic.Data) != string([]byte{0x89, 0x50, 0x4e, 0x47}) {
		t.Fatalf("image %+v", r.Content[1])
	}

	deferred, _ := h.p.DB.Get(bg, "SELECT id, message_id FROM media")
	first := textOf(callTool(t, s, "get_media", map[string]any{"account": "personal", "message_id": db.Int(deferred, "message_id")}))
	match(t, "asked", "asked for it now", first)
	st, _ := h.p.DB.Get(bg, "SELECT status FROM media")
	want(t, "pending", db.Str(st, "status"), "pending")

	plain, _ := h.v.DB.Get(bg, "SELECT id FROM messages WHERE type = 'text'")
	match(t, "no attachment", "no attachment", textOf(callTool(t, s, "get_media", map[string]any{"account": "vorneo", "message_id": db.Int(plain, "id")})))
}

type fakeReader struct{ calls []string }

func (f *fakeReader) Transcribe(_ context.Context, _ []byte, mime, lang string) (string, error) {
	f.calls = append(f.calls, mime+":"+lang)
	return "Pak, rumahnya masih ada?", nil
}

func (f *fakeReader) ToMarkdown(context.Context, []byte, string, string) (string, error) {
	return "", nil
}

// Node (mcp.test.ts): "transcribes a voice note through the reader in the account's language, and says so when there's none".
func TestMCPTranscribesVoiceNotes(t *testing.T) {
	for _, withReader := range []bool{true, false} {
		fr := &fakeReader{}
		var rd reader.Reader
		if withReader {
			rd = fr
		}
		h := newMCPHub(t, rd)
		s := h.connect(h.all)
		vn, _ := h.v.DB.Get(bg, "SELECT id, message_id FROM media WHERE kind = 'audio'")
		k := objects.MediaKey("vorneo", NOW, strings.Repeat("f", 64))
		h.v.Objects.Put(bg, k, []byte{1, 2, 3}, "audio/ogg; codecs=opus")
		h.v.DB.Run(bg, "UPDATE media SET status = 'stored', object_key = ? WHERE id = ?", k, db.Int(vn, "id"))
		out := textOf(callTool(t, s, "get_media", map[string]any{"account": "vorneo", "message_id": db.Int(vn, "message_id")}))
		if withReader {
			match(t, "transcript", `Transcript \(automatic, may be wrong\):\nPak, rumahnya masih ada\?`, out)
			want(t, "calls", strings.Join(fr.calls, ","), "audio/ogg:id")
		} else {
			match(t, "no reader", "No reader is configured", out)
		}
	}
}

// Node (mcp.test.ts): "cuts a long chat by whole messages and says how to get the rest".
func TestMCPCutsALongChatByWholeMessages(t *testing.T) {
	h := newMCPHub(t, nil)
	s := h.connect(h.all)
	long := strings.Repeat("panjang ", 1000)
	var msgs []w.Msg
	k := w.Key{Chat: "6280000000888@s.whatsapp.net"}
	for i := range 30 {
		msgs = append(msgs, w.Text(k, fmt.Sprintf("%d %s", i, long), w.At("2026-11-12T01:00:00Z")+int64(i*60)))
	}
	st := store.New(h.v.DB, true, "all")
	for _, p := range w.HistoryPayloads(t, w.History(msgs, w.HistoryOpts{})) {
		if _, err := st.Ingest(bg, event.KindHistory, p, NOW); err != nil {
			t.Fatal(err)
		}
	}
	row, _ := h.v.DB.Get(bg, "SELECT id FROM chats WHERE wa_id = '6280000000888'")
	out := textOf(callTool(t, s, "get_chat", map[string]any{"account": "vorneo", "chat_id": db.Int(row, "id"), "limit": 30}))
	if jsstr.Len(out) > mcpserver.MaxText {
		t.Fatalf("%d characters", jsstr.Len(out))
	}
	match(t, "cut", `\[cut: \d+ older messages`, out)
	match(t, "older", `Older: call again with before=\d+`, out)
	match(t, "the newest message is kept", `29 panjang`, out)
}

// /mcp serves both protocol eras: go-sdk's client probes server/discover and
// stays on 2026-07-28, while a client pinned to 2025-11-25 (like the old TS
// SDK in Claude Code, mcporter and MCP Hub) goes through initialize. Both see
// the same tools and the same results.
func TestMCPServesBothProtocolEras(t *testing.T) {
	h := newMCPHub(t, nil)
	connect := func(opts *mcp.ClientSessionOptions) *mcp.ClientSession {
		t.Helper()
		client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1.0.0"}, nil)
		s, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{
			Endpoint:             h.srv.URL + "/mcp",
			HTTPClient:           &http.Client{Transport: bearerRT{h.all, http.DefaultTransport}},
			DisableStandaloneSSE: true,
			MaxRetries:           -1,
		}, opts)
		if err != nil {
			t.Fatalf("connect: %v", err)
		}
		t.Cleanup(func() { s.Close() })
		return s
	}
	modern := connect(nil)
	legacy := connect(&mcp.ClientSessionOptions{ProtocolVersion: "2025-11-25"})
	if v := modern.InitializeResult().ProtocolVersion; v != "2026-07-28" {
		t.Fatalf("modern client negotiated %q", v)
	}
	if v := legacy.InitializeResult().ProtocolVersion; v != "2025-11-25" {
		t.Fatalf("legacy client negotiated %q", v)
	}

	names := func(s *mcp.ClientSession) string {
		t.Helper()
		res, err := s.ListTools(context.Background(), nil)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, tl := range res.Tools {
			out = append(out, tl.Name)
		}
		return strings.Join(out, ",")
	}
	if m, l := names(modern), names(legacy); m != l || !strings.Contains(m, "list_chats") {
		t.Fatalf("tools differ:\nmodern: %s\nlegacy: %s", m, l)
	}
	args := map[string]any{"account": "vorneo"}
	if m, l := textOf(callTool(t, modern, "list_chats", args)), textOf(callTool(t, legacy, "list_chats", args)); m != l || !strings.Contains(m, "[chat 1]") {
		t.Fatalf("list_chats differs:\nmodern: %s\nlegacy: %s", m, l)
	}
}
