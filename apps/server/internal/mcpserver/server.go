// Package mcpserver is wa-hub over MCP (streamable HTTP at /mcp,
// stateless): read-only tools over the accounts a token may read. The same
// bearer tokens as /v1 (ADR 0004). Every tool but list_accounts takes
// account. Ported from src/mcp/server.ts; the read tools' names, arguments
// and text output are unchanged.
//
// Read-only by default (ADR 0009): a caller sees send_message only when a
// person gave its key or connection the send scope, on an account whose
// policy allows sending. Without it the tool isn't listed and can't be
// called. No tool writes triage state.
//
// Results are capped like Lumbung's MCP: a row limit per call and about
// 64 KB of text. When a result is cut it says so and says how to get the
// rest, and it is cut by dropping whole rows, never mid-row.
package mcpserver

import (
	"context"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/zakiego/wa-hub/internal/accounts"
	"github.com/zakiego/wa-hub/internal/db"
	"github.com/zakiego/wa-hub/internal/objects"
	"github.com/zakiego/wa-hub/internal/outbox"
	"github.com/zakiego/wa-hub/internal/queries"
	"github.com/zakiego/wa-hub/internal/reader"
	"github.com/zakiego/wa-hub/internal/stats"
	"github.com/zakiego/wa-hub/internal/tokens"
)

// Account is one account the tools read.
type Account struct {
	Account accounts.Account
	DB      db.DB
	Objects objects.Store // may be nil
}

// Options configures the tools.
type Options struct {
	Accounts []Account
	// List, when set, is called for each request instead of Accounts, so
	// accounts added from the dashboard show up without a restart (ADR 0010).
	List func() []Account
	// Reader reads documents and voice notes for get_media; nil serves
	// images and text only.
	Reader reader.Reader
	Now    func() int64
}

// Handler serves MCP for the principal the auth layer put in each request's
// context (tokens.WithPrincipal). A server is built per request for it.
func Handler(o Options) http.Handler {
	return mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		return newServer(o, tokens.PrincipalFrom(r.Context()))
	}, &mcp.StreamableHTTPOptions{
		Stateless:    true,
		JSONResponse: true,
		// Every request needs a bearer token a DNS-rebinding page can't have,
		// and behind the tunnel the Host is the public name.
		DisableLocalhostProtection: true,
	})
}

func boolp(b bool) *bool { return &b }

func textResult(t string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: t}}}
}

func failResult(t string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: t}}, IsError: true}
}

type server struct {
	o    Options
	p    *tokens.Principal
	byID map[string]*Account
}

func newServer(o Options, p *tokens.Principal) *mcp.Server {
	if o.List != nil {
		o.Accounts = o.List()
	}
	s := &server{o: o, p: p, byID: map[string]*Account{}}
	for i := range o.Accounts {
		s.byID[o.Accounts[i].Account.ID] = &o.Accounts[i]
	}
	srv := mcp.NewServer(&mcp.Implementation{Name: "wa-hub", Version: "1.0.0"}, nil)
	for _, t := range s.tools() {
		t := t
		tool := &mcp.Tool{
			Name:        t.name,
			Title:       t.title,
			Description: t.desc,
			InputSchema: schema(t.params),
			// A write tool reaches people outside wa-hub, and can't be taken back.
			Annotations: &mcp.ToolAnnotations{ReadOnlyHint: !t.write, DestructiveHint: boolp(false), IdempotentHint: t.idempotent, OpenWorldHint: boolp(t.write)},
		}
		srv.AddTool(tool, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args, err := parse(req.Params.Arguments, t.params)
			if err != nil {
				return failResult(fmt.Sprintf("Invalid arguments for tool %s: %v", t.name, err)), nil
			}
			res, err := t.run(ctx, args)
			if err != nil {
				return failResult(err.Error()), nil
			}
			return res, nil
		})
	}
	return srv
}

type tool struct {
	name, title, desc string
	params            []param
	idempotent        bool
	// write marks a tool that changes something outside wa-hub.
	write bool
	run   func(ctx context.Context, args map[string]any) (*mcp.CallToolResult, error)
}

var accountParam = param{name: "account", kind: "string", min: f(1), max: f(32), desc: `Account id from list_accounts, e.g. "vorneo"`}

// open is the account, or a tool error. Unknown and not-allowed read the same.
func (s *server) open(id string) (*Account, *mcp.CallToolResult) {
	a := s.byID[id]
	if a == nil || !s.p.CanRead(id) {
		return nil, failResult(`No account "` + id + `" for this token. Call list_accounts for the ones it can read.`)
	}
	return a, nil
}

func (s *server) now() int64 { return s.o.Now() }

// canSend says whether the caller may send from account id.
func (s *server) canSend(id string) bool {
	a := s.byID[id]
	return a != nil && a.Account.Policy.Send && s.p.Can(id, tokens.ScopeSend)
}

func (s *server) tools() []tool {
	list := s.readTools()
	for id := range s.byID {
		if s.canSend(id) {
			return append(list, tool{
				name: "send_message", title: "Send a WhatsApp message", write: true,
				desc: "Send one plain text message to a chat, from the account's own WhatsApp number. It goes to a real person and can't be taken back, so send only what the user asked you to send, worded as they approved. The message is queued and sent within seconds; get_chat shows it once it's out. Only accounts with sending on take it.",
				params: []param{
					accountParam,
					{name: "chat_id", kind: "integer", positive: true, desc: "The [chat <id>] from list_chats or search_messages"},
					{name: "text", kind: "string", min: f(1), max: f(outbox.MaxBody), desc: "The message, exactly as it should be sent"},
				},
				run: s.sendText,
			})
		}
	}
	return list
}

func (s *server) sendText(ctx context.Context, args map[string]any) (*mcp.CallToolResult, error) {
	id := str(args, "account")
	a, bad := s.open(id)
	if bad != nil {
		return bad, nil
	}
	if !s.canSend(id) {
		return failResult(`Sending is off for account "` + id + `", or this connection may only read it.`), nil
	}
	chat, err := queries.GetChat(ctx, a.DB, id, integer(args, "chat_id"))
	if err != nil {
		return nil, err
	}
	if chat == nil {
		return failResult(fmt.Sprintf("No chat %d in account %q.", integer(args, "chat_id"), id)), nil
	}
	it, err := outbox.Enqueue(ctx, a.DB, id, chat.ID, str(args, "text"), "mcp:"+s.p.Name, s.now())
	if err != nil {
		return failResult("Not queued: " + err.Error()), nil
	}
	return textResult(fmt.Sprintf("Queued as outbox %d for chat %d. It is sent within seconds while WhatsApp is connected, and dropped unsent after 2 minutes if it isn't. Read the chat again to confirm.", it.ID, chat.ID)), nil
}

func (s *server) readTools() []tool {
	return []tool{
		{
			name: "list_accounts", title: "List WhatsApp accounts", idempotent: true,
			desc: "The WhatsApp accounts this token can read, with each one's connection state and how many chats wait for a reply. Start here: every other tool takes one of these ids as `account`.",
			run:  s.listAccounts,
		},
		{
			name: "list_chats", title: "List chats", idempotent: true,
			desc: `Chats in one account. tab "unanswered" (default) is DMs waiting for a reply, oldest wait first; "all" is every chat, newest first; "snoozed" is chats snoozed into the future. Each line starts with [chat <id>] for get_chat. Use search_messages to find a chat by name, number or words instead. The same page comes back as structuredContent {account, tab, zone, chats: [{id, kind, name, waId, awaitingSince, lastMessageAt, unansweredCount, preview}], nextCursor} for programs.`,
			params: []param{
				accountParam,
				{name: "tab", kind: "enum", enum: []string{"unanswered", "all", "snoozed"}, def: "unanswered"},
				{name: "limit", kind: "integer", min: f(1), max: f(100), def: int64(30), desc: "Chats per page, up to 100"},
				{name: "cursor", kind: "string", max: f(100), optional: true, desc: "next_cursor from the previous page"},
				{name: "since", kind: "integer", min: f(0), optional: true, desc: "Only chats whose wait began at or after this time (Unix ms)"},
			},
			run: s.listChats,
		},
		{
			name: "get_chat", title: "Read a chat", idempotent: true,
			desc: "Messages in one chat, oldest first, ending at the newest unless `before` (a message id: older page) or `around` (a message id from search_messages: the page around it) is given. Each line starts with [<message id>]. A reply ends with (replying to [<message id>] ...), the message it quotes: pass that id as `around` to read it in context. Attachments show their status; a stored or deferred one can be opened with get_media. Also lists the chat's notes and external refs.",
			params: []param{
				accountParam,
				{name: "chat_id", kind: "integer", positive: true, desc: "The [chat <id>] from list_chats or search_messages"},
				{name: "before", kind: "integer", positive: true, optional: true, desc: "Return messages older than this message id"},
				{name: "around", kind: "integer", positive: true, optional: true, desc: "Return the page around this message id"},
				{name: "limit", kind: "integer", min: f(1), max: f(200), def: int64(50), desc: "Messages per page, up to 200"},
			},
			run: s.getChat,
		},
		{
			name: "search_messages", title: "Search messages", idempotent: true,
			desc: `Full-text search over one account's messages, plus chats whose name or number matches. Words match as prefixes ("rumah banjar" finds "rumah di Banjarbaru"); a number like 0812... matches +62812.... Hits are newest first, each with its chat id and message id; open one with get_chat around=<message id>.`,
			params: []param{
				accountParam,
				{name: "query", kind: "string", min: f(1), max: f(200)},
				{name: "limit", kind: "integer", min: f(1), max: f(50), def: int64(20), desc: "Message hits, up to 50"},
			},
			run: s.search,
		},
		{
			name: "get_media", title: "Open an attachment", idempotent: false,
			desc: "One message's attachment, read for you: an image comes back as an image, a text file as its text, and when a reader is configured, a document as its text and a voice note as a transcript (automatic, may be wrong). On an account that downloads media on demand, the first call asks for the file and says to try again in about a minute.",
			params: []param{
				accountParam,
				{name: "message_id", kind: "integer", positive: true, desc: "The [<message id>] of a message with an attachment, from get_chat"},
			},
			run: s.getMedia,
		},
		{
			name: "get_stats", title: "Account stats", idempotent: true,
			desc: "Per-day messages in and out, new chats, and median first-response time counted in the account's business hours, for DMs over the last `days` days. Also how many chats waited over 2 hours. Days are in the account's time zone.",
			params: []param{
				accountParam,
				{name: "days", kind: "integer", min: f(1), max: f(180), def: int64(30)},
			},
			run: s.getStats,
		},
	}
}

func (s *server) listAccounts(ctx context.Context, _ map[string]any) (*mcp.CallToolResult, error) {
	var out []string
	for i := range s.o.Accounts {
		a := &s.o.Accounts[i]
		if !s.p.CanRead(a.Account.ID) {
			continue
		}
		h, err := queries.HealthOf(ctx, a.DB, a.Account.ID, s.now())
		if err != nil {
			return nil, err
		}
		c, err := queries.CountsOf(ctx, a.DB, a.Account.ID, s.now())
		if err != nil {
			return nil, err
		}
		stale := ""
		if h.Stale {
			stale = ", stale"
		}
		out = append(out, fmt.Sprintf("- %s (%s): socket %s%s; %d waiting for a reply, %d snoozed, %d chats; zone %s",
			a.Account.ID, a.Account.Label, h.Socket, stale, c.Unanswered, c.Snoozed, c.All, a.Account.Policy.Timezone))
	}
	if len(out) == 0 {
		return textResult("This token can't read any account."), nil
	}
	return textResult(strings.Join(out, "\n")), nil
}

func (s *server) listChats(ctx context.Context, args map[string]any) (*mcp.CallToolResult, error) {
	a, bad := s.open(str(args, "account"))
	if bad != nil {
		return bad, nil
	}
	zone := a.Account.Policy.Timezone
	tab := str(args, "tab")
	var cursor *string
	if c, ok := args["cursor"].(string); ok {
		cursor = &c
	}
	opts := queries.ListOptions{Tab: tab, Now: s.now(), Limit: int(integer(args, "limit")), Cursor: cursor}
	if since := optInt(args, "since"); since != nil {
		opts.Since = *since
	}
	chats, next, err := queries.ListChats(ctx, a.DB, a.Account.ID, opts)
	if err != nil {
		return nil, err
	}
	structured := chatsStructured(a.Account.ID, tab, zone, chats, next)
	if len(chats) == 0 {
		r := textResult(`No chats in "` + tab + `".`)
		r.StructuredContent = structured
		return r, nil
	}
	r := textResult(FitRows(chats, func(rows []queries.ChatItem, cut int) string {
		parts := []string{fmt.Sprintf("%d chats (%s, times in %s):", len(rows), tab, zone)}
		for _, c := range rows {
			parts = append(parts, chatLine(c, zone))
		}
		if cut > 0 {
			parts = append(parts, fmt.Sprintf("[cut: %d more chats on this page didn't fit; call again with a smaller limit]", cut))
		}
		if next != nil {
			parts = append(parts, `More: call again with cursor="`+*next+`".`)
		}
		return lines(parts...)
	}))
	r.StructuredContent = structured
	return r, nil
}

// chatsStructured is list_chats as JSON for programs (Palui's proactive
// engine): the whole page, never cut to fit like the text.
func chatsStructured(account, tab, zone string, chats []queries.ChatItem, next *string) map[string]any {
	list := make([]map[string]any, 0, len(chats))
	for _, c := range chats {
		kind := "dm"
		if c.Kind != nil && *c.Kind != "" {
			kind = *c.Kind
		}
		list = append(list, map[string]any{
			"id": c.ID, "kind": kind, "name": ChatName(c), "waId": c.WaID,
			"awaitingSince": c.AwaitingSince, "lastMessageAt": c.LastMessageAt,
			"unansweredCount": c.UnansweredCount, "preview": previewOf(c),
		})
	}
	return map[string]any{"account": account, "tab": tab, "zone": zone, "chats": list, "nextCursor": next}
}

func (s *server) getChat(ctx context.Context, args map[string]any) (*mcp.CallToolResult, error) {
	account := str(args, "account")
	a, bad := s.open(account)
	if bad != nil {
		return bad, nil
	}
	zone := a.Account.Policy.Timezone
	id := integer(args, "chat_id")
	chat, err := queries.GetChat(ctx, a.DB, a.Account.ID, id)
	if err != nil {
		return nil, err
	}
	if chat == nil {
		return failResult(fmt.Sprintf("No chat %d in %s. list_chats or search_messages give valid ids.", id, account)), nil
	}
	page, err := queries.ChatMessages(ctx, a.DB, chat.ID, queries.PageOptions{Before: optInt(args, "before"), Around: optInt(args, "around"), Limit: int(integer(args, "limit"))})
	if err != nil {
		return nil, err
	}
	events, err := queries.ChatEvents(ctx, a.DB, chat.ID)
	if err != nil {
		return nil, err
	}
	var notes []queries.Event
	for _, e := range events {
		if e.Kind == "note" {
			notes = append(notes, e)
		}
	}
	refs, err := queries.ExternalRefs(ctx, a.DB, chat.ID)
	if err != nil {
		return nil, err
	}
	// Cut from the oldest end: the newest messages are the ones asked for.
	newestFirst := make([]queries.MessageItem, len(page.Messages))
	for i, m := range page.Messages {
		newestFirst[len(page.Messages)-1-i] = m
	}
	return textResult(FitRows(newestFirst, func(rows []queries.MessageItem, cut int) string {
		shown := make([]queries.MessageItem, len(rows))
		for i, m := range rows {
			shown[len(rows)-1-i] = m
		}
		head := fmt.Sprintf("Chat %d: %s", chat.ID, ChatName(*chat))
		if chat.WaID != nil && *chat.WaID != "" {
			head += " (+" + *chat.WaID + ")"
		}
		kind := ""
		if chat.Kind != nil {
			kind = *chat.Kind
		}
		head += ", " + kind + ", state " + chat.State
		if chat.NeedsReply {
			head += ", waiting since " + timeIn(zone, chat.AwaitingSince)
		}
		head += ". Times in " + zone + "."
		parts := []string{head}
		if len(refs) > 0 {
			var rs []string
			for _, r := range refs {
				x := r.System + ":" + r.Ref
				if r.URL != nil && *r.URL != "" {
					x += " " + *r.URL
				}
				rs = append(rs, x)
			}
			parts = append(parts, "Refs: "+strings.Join(rs, ", "))
		}
		if len(notes) > 0 {
			var ns []string
			for _, n := range notes {
				body := "null"
				if n.Body != nil {
					body = *n.Body
				}
				ns = append(ns, "  - "+at(zone, n.CreatedAt)+" "+n.Actor+": "+body)
			}
			parts = append(parts, "Notes:\n"+strings.Join(ns, "\n"))
		}
		if page.HasOlder || cut > 0 {
			first := "undefined"
			if len(shown) > 0 {
				first = strconv.FormatInt(shown[0].ID, 10)
			}
			parts = append(parts, "Older: call again with before="+first+".")
		}
		for _, m := range shown {
			parts = append(parts, messageLine(m, *chat, zone))
		}
		if cut > 0 {
			parts = append(parts, fmt.Sprintf("[cut: %d older messages on this page didn't fit in %d KB]", cut, MaxText/1000))
		}
		if page.HasNewer {
			parts = append(parts, "Newer messages exist: call again without before/around for the latest.")
		}
		return lines(parts...)
	})), nil
}

func (s *server) search(ctx context.Context, args map[string]any) (*mcp.CallToolResult, error) {
	a, bad := s.open(str(args, "account"))
	if bad != nil {
		return bad, nil
	}
	zone := a.Account.Policy.Timezone
	query := str(args, "query")
	r, err := queries.Search(ctx, a.DB, a.Account.ID, query, int(integer(args, "limit")))
	if err != nil {
		return nil, err
	}
	if len(r.Chats) == 0 && len(r.Messages) == 0 {
		return textResult(`Nothing matches "` + query + `".`), nil
	}
	return textResult(FitRows(r.Messages, func(rows []queries.Hit, cut int) string {
		var parts []string
		if len(r.Chats) > 0 {
			var cs []string
			for _, c := range r.Chats {
				cs = append(cs, chatLine(c, zone))
			}
			parts = append(parts, `Chats matching "`+query+`":`+"\n"+strings.Join(cs, "\n"))
		}
		if len(rows) > 0 {
			parts = append(parts, "Messages (newest first, times in "+zone+"):")
		}
		for _, m := range rows {
			name := "?"
			if m.Chat != nil {
				name = ChatName(*m.Chat)
			}
			who := "me"
			if m.Direction != "out" {
				who = "them"
				if m.SenderName != nil {
					who = *m.SenderName
				}
			}
			deleted := ""
			if m.Revoked {
				deleted = "(deleted) "
			}
			parts = append(parts, fmt.Sprintf("- [chat %d, message %d] %s %s, %s: %s%s", m.ChatID, m.ID, at(zone, m.SentAt), name, who, deleted, markRe.ReplaceAllString(m.Snippet, "**")))
		}
		if cut > 0 {
			parts = append(parts, fmt.Sprintf("[cut: %d more hits didn't fit; narrow the query]", cut))
		}
		return lines(parts...)
	})), nil
}

func (s *server) getMedia(ctx context.Context, args map[string]any) (*mcp.CallToolResult, error) {
	account := str(args, "account")
	a, bad := s.open(account)
	if bad != nil {
		return bad, nil
	}
	zone := a.Account.Policy.Timezone
	messageID := integer(args, "message_id")
	row, err := a.DB.Get(ctx, `SELECT m.id, m.chat_id, m.direction, m.sender_name, m.sent_at, md.id AS md_id, md.kind, md.mime, md.bytes, md.filename,
             md.voice_note, md.status, md.object_key
           FROM messages m LEFT JOIN media md ON md.message_id = m.id WHERE m.id = ? AND m.account_id = ?`, messageID, a.Account.ID)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return failResult(fmt.Sprintf("No message %d in %s. get_chat lists message ids.", messageID, account)), nil
	}
	chat, err := queries.GetChat(ctx, a.DB, a.Account.ID, db.Int(row, "chat_id"))
	if err != nil {
		return nil, err
	}
	chatName := "?"
	if chat != nil {
		chatName = ChatName(*chat)
	}
	what := "message"
	if row["md_id"] != nil {
		what = db.Str(row, "kind")
		if db.Int(row, "voice_note") != 0 {
			what = "voice note"
		}
	}
	who := "me"
	if db.Str(row, "direction") != "out" {
		switch {
		case row["sender_name"] != nil:
			who = db.Str(row, "sender_name")
		case chat != nil:
			who = chatName
		default:
			who = "them"
		}
	}
	header := fmt.Sprintf(`%s in "%s", %s, %s`, who, chatName, at(zone, db.Int(row, "sent_at")), what)
	if fn := db.Str(row, "filename"); fn != "" {
		header += ` "` + fn + `"`
	}
	mime := db.Str(row, "mime")
	if mime != "" {
		header += ", " + BaseMime(mime)
	}
	say := func(body string) *mcp.CallToolResult { return textResult(header + "\n\n" + body) }
	if row["md_id"] == nil {
		return say("This message has no attachment."), nil
	}
	st := db.Str(row, "status")
	if st == "deferred" || st == "pending" || st == "expired" {
		if st == "deferred" {
			if _, _, err := queries.RequestMedia(ctx, a.DB, db.Int(row, "md_id")); err != nil {
				return nil, err
			}
		}
		why := "asked for it now"
		if st == "expired" {
			why = "waiting for the phone to re-upload it"
		}
		return say("The file isn't downloaded yet (" + why + "). Try again in about a minute."), nil
	}
	key := db.Str(row, "object_key")
	if st != "stored" || key == "" {
		return say("The file wasn't kept (status: " + st + "), so it can't be opened."), nil
	}
	plan := MediaPlan(mime)
	if plan == PlanNone {
		return say("This kind of file can't be read through a tool. Open it in the wa-hub dashboard."), nil
	}
	limit := MaxBytes[plan]
	tooBig := fmt.Sprintf("The file is too big to read here (limit %d MB).", int64(math.Floor(float64(limit)/1e6+0.5)))
	if row["bytes"] != nil && db.Int(row, "bytes") > limit {
		return say(tooBig), nil
	}
	if (plan == PlanDocument || plan == PlanAudio) && s.o.Reader == nil {
		return say("No reader is configured on this wa-hub, so documents and voice notes can't be read."), nil
	}
	language := a.Account.Policy.Transcription
	if plan == PlanAudio && (language == nil || *language == "") {
		return say("Transcription is off for " + account + "."), nil
	}
	if a.Objects == nil {
		return failResult("The object store is not configured on this wa-hub."), nil
	}
	res, err := a.Objects.Get(ctx, key, objects.GetOptions{})
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.Status == 404 {
		return say("The file is missing from storage."), nil
	}
	if res.Status != 200 {
		return failResult(fmt.Sprintf("Storage answered %d. Try again later.", res.Status)), nil
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return say(tooBig), nil
	}
	base := BaseMime(mime)
	switch plan {
	case PlanImage:
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: header}, &mcp.ImageContent{Data: b, MIMEType: base}}}, nil
	case PlanText:
		text := strings.TrimPrefix(strings.ToValidUTF8(string(b), string(utf8.RuneError)), "\ufeff")
		if clipped := ClipText(text); clipped != "" {
			return say(clipped), nil
		}
		return say("(empty file)"), nil
	case PlanDocument:
		filename := db.Str(row, "filename")
		if row["filename"] == nil {
			filename = fmt.Sprintf("file-%d", messageID)
		}
		md, err := s.o.Reader.ToMarkdown(ctx, b, base, filename)
		if err != nil {
			return failResult("Reading the file failed: " + err.Error()), nil
		}
		body := queries.TrimJS(manyNewlines.ReplaceAllString(md, "\n\n"))
		hasText := false
		for _, l := range strings.Split(body, "\n") {
			if t := queries.TrimJS(l); t != "" && !strings.HasPrefix(t, "#") {
				hasText = true
				break
			}
		}
		if !hasText {
			return say("The file has no readable text, likely a scan or a photo."), nil
		}
		return say(ClipText(body)), nil
	}
	transcript, err := s.o.Reader.Transcribe(ctx, b, base, *language)
	if err != nil {
		return failResult("Reading the file failed: " + err.Error()), nil
	}
	if transcript == "" {
		return say("No speech to transcribe."), nil
	}
	return say("Transcript (automatic, may be wrong):\n" + ClipText(transcript)), nil
}

func (s *server) getStats(ctx context.Context, args map[string]any) (*mcp.CallToolResult, error) {
	account := str(args, "account")
	a, bad := s.open(account)
	if bad != nil {
		return bad, nil
	}
	p := a.Account.Policy
	st, err := stats.Stats(ctx, a.DB, a.Account.ID, stats.Options{Days: float64(integer(args, "days")), Now: s.now(), Timezone: p.Timezone, Open: p.BusinessHours.Open, Close: p.BusinessHours.Close})
	if err != nil {
		return nil, err
	}
	status, err := queries.StatusOf(ctx, a.DB, a.Account.ID, s.now())
	if err != nil {
		return nil, err
	}
	parts := []string{
		fmt.Sprintf("%s, last %d days (%s, business hours %d:00 to %d:00):", account, st.Days, st.BusinessHours.Tz, st.BusinessHours.Open, st.BusinessHours.Close),
		fmt.Sprintf("In %d, out %d, new chats %d, median first response %s over %d replies, %d waiting over 2 h now.",
			st.Totals.In, st.Totals.Out, st.Totals.NewChats, dur(st.Totals.MedianResponseMs), st.Totals.Responses, st.Totals.WaitingOver2h),
	}
	if st.HistoryPending > 0 {
		parts = append(parts, fmt.Sprintf(`%d chats are still backfilling history, so "new chats" may be low.`, st.HistoryPending))
	}
	parts = append(parts,
		fmt.Sprintf("Archive: %d chats, %d messages; history sync %s; media %d stored, %d waiting, %d on demand.",
			status.Totals.Chats, status.Totals.Messages, status.Account.HistorySync, status.Media.Stored, status.Media.Pending, status.Media.Deferred),
		"day        in  out  new  median",
	)
	for _, d := range st.Series {
		if d.In == 0 && d.Out == 0 && d.NewChats == 0 {
			continue
		}
		parts = append(parts, d.Day+" "+padStart(d.In, 3)+" "+padStart(d.Out, 4)+" "+padStart(d.NewChats, 4)+"  "+dur(d.MedianResponseMs))
	}
	return textResult(lines(parts...)), nil
}
