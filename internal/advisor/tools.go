package advisor

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"

	"github.com/zakiego/wa-hub/internal/hubdb"
	"github.com/zakiego/wa-hub/internal/queries"
)

// The tools the model gets. None of them writes to WhatsApp or to wa-hub:
// suggest_replies only hands drafts to the panel, the two WhatsApp tools
// read this one account, and the context tools reach the connected MCP
// servers under the read-only rule in mcp.go.

const (
	toolSuggest = "suggest_replies"
	toolSearch  = "search_messages"
	toolRead    = "read_chat"
	toolFind    = "find_context_tools"
	toolCall    = "call_context_tool"
	// catalogMax is how many context tools are listed in the prompt by name.
	// Past it the model is told to search.
	catalogMax = 60
)

type toolbox struct {
	s       *Service
	acc     Account
	params  []anthropic.ToolUnionParam
	servers []hubdb.Server
	tools   []Tool
	// catalog is the system prompt's list of connected systems.
	catalog string
	// replies is what the last suggest_replies call offered.
	replies []Reply
}

func object(props map[string]any, required ...string) anthropic.ToolInputSchemaParam {
	return anthropic.ToolInputSchemaParam{
		Properties:  props,
		Required:    required,
		ExtraFields: map[string]any{"additionalProperties": false},
	}
}

func define(name, desc string, schema anthropic.ToolInputSchemaParam) anthropic.ToolUnionParam {
	return anthropic.ToolUnionParam{OfTool: &anthropic.ToolParam{Name: name, Description: anthropic.String(desc), InputSchema: schema}}
}

// toolbox gathers the tools for one request. A connected server that can't
// be reached is left out and named in the catalog, so one dead server never
// stops a draft.
func (s *Service) toolbox(ctx context.Context, acc Account) (*toolbox, error) {
	tb := &toolbox{s: s, acc: acc}
	tb.params = []anthropic.ToolUnionParam{
		define(toolSuggest,
			"Show the owner drafts to pick from. Call it once per answer, with every draft in one call. Each draft is one WhatsApp message, written exactly as the owner would send it.",
			object(map[string]any{
				"replies": map[string]any{
					"type":        "array",
					"description": "Two to four drafts, the one you would send first.",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"label": map[string]any{"type": "string", "description": "Two to four words naming the move, in the language the owner uses with you."},
							"text":  map[string]any{"type": "string", "description": "The message, ready to send. A gap the owner must fill goes in [square brackets]."},
							"note":  map[string]any{"type": "string", "description": "One short line on when to pick this one, or an empty string."},
						},
						"required":             []string{"label", "text", "note"},
						"additionalProperties": false,
					},
				},
			}, "replies")),
		define(toolSearch,
			"Full-text search over every message in this WhatsApp account, and chats by name or number. Words match as prefixes. Hits are newest first, each with its chat id; read_chat opens one.",
			object(map[string]any{
				"query": map[string]any{"type": "string", "description": "Words to look for, or a name or number."},
			}, "query")),
		define(toolRead,
			"Read messages from any chat in this account, oldest first. Without before_message_id it returns the newest ones.",
			object(map[string]any{
				"chat_id":           map[string]any{"type": "integer", "description": "A chat id from search_messages, or this chat's."},
				"before_message_id": map[string]any{"type": "integer", "description": "Return the messages older than this one."},
			}, "chat_id")),
	}

	all, err := s.o.Hub.Servers(ctx)
	if err != nil {
		return nil, err
	}
	var lines []string
	for _, v := range all {
		if !v.Enabled {
			continue
		}
		tools, err := s.servers.allowed(ctx, v)
		if err != nil {
			s.o.Log(fmt.Sprintf("[advisor] context server %s unreachable: %s", v.Name, err))
			lines = append(lines, fmt.Sprintf("- %s: unreachable right now, skip it.", v.Name))
			continue
		}
		if len(tools) == 0 {
			continue
		}
		tb.servers = append(tb.servers, v)
		tb.tools = append(tb.tools, tools...)
		mode := "read-only tools"
		if v.AllowWrite {
			mode = "tools, including ones that change things: use those only when the owner asks"
		}
		lines = append(lines, fmt.Sprintf("- %s: %d %s.", v.Name, len(tools), mode))
	}
	if len(tb.tools) == 0 {
		tb.catalog = strings.Join(lines, "\n")
		return tb, nil
	}
	sort.SliceStable(tb.tools, func(i, j int) bool {
		if tb.tools[i].Server != tb.tools[j].Server {
			return tb.tools[i].Server < tb.tools[j].Server
		}
		return tb.tools[i].Name < tb.tools[j].Name
	})
	var b strings.Builder
	b.WriteString(strings.Join(lines, "\n"))
	if len(tb.tools) <= catalogMax {
		b.WriteString("\n\nTheir tools (call find_context_tools for a tool's arguments, then call_context_tool):\n")
		for _, t := range tb.tools {
			fmt.Fprintf(&b, "- %s / %s: %s\n", t.Server, t.Name, oneLine(firstSentence(t.Description), 160))
		}
	} else {
		// Too many to list one by one: name the systems behind them, so the
		// model knows what exists and asks for one system's tools.
		fmt.Fprintf(&b, "\n\nThat is %d tools, in these groups (tools in each):\n", len(tb.tools))
		for _, g := range groups(tb.tools) {
			fmt.Fprintf(&b, "- %s (%d)\n", g.name, g.n)
		}
		b.WriteString("\nPass a group's name to find_context_tools to list its tools, or a few words for what you need. Then call_context_tool.")
	}
	tb.catalog = b.String()
	tb.params = append(tb.params,
		define(toolFind,
			"Search the connected systems' tools by keyword. Returns each match with its server, description and argument schema.",
			object(map[string]any{
				"query": map[string]any{"type": "string", "description": "What you need, in a few words: \"search memory\", \"deals\", \"tasks today\"."},
			}, "query")),
		anthropic.ToolUnionParam{OfTool: &anthropic.ToolParam{
			Name:        toolCall,
			Description: anthropic.String("Call one tool of a connected system. Take server, tool and the argument names from find_context_tools."),
			InputSchema: anthropic.ToolInputSchemaParam{
				Properties: map[string]any{
					"server":    map[string]any{"type": "string"},
					"tool":      map[string]any{"type": "string"},
					"arguments": map[string]any{"type": "object", "description": "The tool's arguments, as its schema says."},
				},
				Required: []string{"server", "tool"},
			},
		}},
	)
	return tb, nil
}

// groupOf is the system a tool belongs to: a gateway names its tools
// <system>__<tool>, and any other server is one system.
func groupOf(t Tool) string {
	if i := strings.Index(t.Name, "__"); i > 0 {
		return t.Name[:i]
	}
	return t.Server
}

type group struct {
	name string
	n    int
}

func groups(tools []Tool) []group {
	var out []group
	at := map[string]int{}
	for _, t := range tools {
		g := groupOf(t)
		i, ok := at[g]
		if !ok {
			i = len(out)
			at[g] = i
			out = append(out, group{name: g})
		}
		out[i].n++
	}
	return out
}

func firstSentence(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if i := strings.Index(s, ". "); i > 0 {
		return s[:i+1]
	}
	return s
}

// run executes one tool call. out goes back to the model; failed marks it as
// an error; looked is a short note on what was read, for the owner.
func (tb *toolbox) run(ctx context.Context, name string, input json.RawMessage) (out string, failed bool, looked string) {
	fail := func(format string, a ...any) (string, bool, string) { return fmt.Sprintf(format, a...), true, "" }
	switch name {
	case toolSuggest:
		var in struct {
			Replies []Reply `json:"replies"`
		}
		if err := json.Unmarshal(input, &in); err != nil {
			return fail("invalid arguments: %s", err)
		}
		var kept []Reply
		for _, r := range in.Replies {
			r.Label, r.Text, r.Note = strings.TrimSpace(r.Label), strings.TrimSpace(r.Text), strings.TrimSpace(r.Note)
			if r.Text != "" && len(kept) < 4 {
				kept = append(kept, r)
			}
		}
		if len(kept) == 0 {
			return fail("no draft had any text; call it again with drafts")
		}
		tb.replies = kept
		return fmt.Sprintf("Shown to the owner: %d drafts. Now add your one or two sentences.", len(kept)), false, ""
	case toolSearch:
		var in struct {
			Query string `json:"query"`
		}
		if err := json.Unmarshal(input, &in); err != nil || strings.TrimSpace(in.Query) == "" {
			return fail("query is required")
		}
		res, err := queries.Search(ctx, tb.acc.DB, tb.acc.ID, in.Query, 20)
		if err != nil {
			return fail("search failed: %s", err)
		}
		loc := tb.acc.zone()
		var b strings.Builder
		for _, c := range res.Chats {
			fmt.Fprintf(&b, "chat %d: %s (%s)\n", c.ID, chatName(&c), kindOf(&c))
		}
		for _, h := range res.Messages {
			who := "Me"
			chat := "?"
			if h.Chat != nil {
				chat = chatName(h.Chat)
			}
			if h.Direction != "out" {
				who = chat
				if h.SenderName != nil && *h.SenderName != "" {
					who = *h.SenderName
				}
			}
			snippet := strings.NewReplacer(queries.MarkStart, "", queries.MarkEnd, "", "\n", " ").Replace(h.Snippet)
			fmt.Fprintf(&b, "[chat %d, %s, message %d, %s] %s: %s\n", h.ChatID, chat, h.ID, time.UnixMilli(h.SentAt).In(loc).Format("2 Jan 2006"), who, snippet)
		}
		if b.Len() == 0 {
			return "Nothing found.", false, "WhatsApp: " + oneLine(in.Query, 60)
		}
		return clip(b.String(), maxResult), false, "WhatsApp: " + oneLine(in.Query, 60)
	case toolRead:
		var in struct {
			ChatID int64  `json:"chat_id"`
			Before *int64 `json:"before_message_id"`
		}
		if err := json.Unmarshal(input, &in); err != nil || in.ChatID <= 0 {
			return fail("chat_id is required")
		}
		chat, err := queries.GetChat(ctx, tb.acc.DB, tb.acc.ID, in.ChatID)
		if err != nil {
			return fail("read failed: %s", err)
		}
		if chat == nil {
			return fail("no chat %d in this account", in.ChatID)
		}
		page, err := queries.ChatMessages(ctx, tb.acc.DB, chat.ID, queries.PageOptions{Before: in.Before, Limit: 60})
		if err != nil {
			return fail("read failed: %s", err)
		}
		name := chatName(chat)
		var b strings.Builder
		fmt.Fprintf(&b, "Chat %d with %s (%s)\n", chat.ID, name, kindOf(chat))
		if page.HasOlder && len(page.Messages) > 0 {
			fmt.Fprintf(&b, "(older messages: before_message_id=%d)\n", page.Messages[0].ID)
		}
		for _, m := range page.Messages {
			if l := line(m, name, kindOf(chat) == "group", tb.acc.zone()); l != "" {
				b.WriteString(l + "\n")
			}
		}
		return clip(b.String(), maxResult), false, "Chat: " + name
	case toolFind:
		var in struct {
			Query string `json:"query"`
		}
		_ = json.Unmarshal(input, &in)
		query := strings.ToLower(strings.TrimSpace(in.Query))
		// A group's name lists the whole group, by name and one line each.
		var named []Tool
		for _, t := range tb.tools {
			if strings.ToLower(groupOf(t)) == query {
				named = append(named, t)
			}
		}
		if len(named) > 0 {
			var b strings.Builder
			fmt.Fprintf(&b, "%d tools in %s. Search a tool's name to see its arguments.\n", len(named), query)
			for _, t := range named {
				fmt.Fprintf(&b, "server=%s tool=%s: %s\n", t.Server, t.Name, oneLine(firstSentence(t.Description), 140))
			}
			return clip(b.String(), maxResult), false, ""
		}
		words := strings.FieldsFunc(query, func(r rune) bool { return r == ' ' || r == '_' || r == '-' || r == ',' })
		type scored struct {
			t Tool
			n int
		}
		var hits []scored
		for _, t := range tb.tools {
			name := strings.ToLower(t.Name)
			hay := strings.ToLower(t.Server + " " + t.Description)
			n := 0
			if name == query {
				n += 10
			}
			for _, w := range words {
				if strings.Contains(name, w) {
					n += 3
				} else if strings.Contains(hay, w) {
					n++
				}
			}
			if n > 0 {
				hits = append(hits, scored{t, n})
			}
		}
		sort.SliceStable(hits, func(i, j int) bool { return hits[i].n > hits[j].n })
		if len(hits) == 0 {
			return "No tool matches. Try a group's name, or one word.", false, ""
		}
		var b strings.Builder
		for i, h := range hits {
			if i >= 14 {
				fmt.Fprintf(&b, "… and %d more. Narrow the words, or pass a group's name.\n", len(hits)-i)
				break
			}
			if i < 5 {
				// The best matches come with their arguments, ready to call.
				schema, _ := json.Marshal(h.t.Schema)
				fmt.Fprintf(&b, "server=%s tool=%s\n%s\narguments schema: %s\n\n", h.t.Server, h.t.Name, oneLine(h.t.Description, 500), clip(string(schema), 1800))
				continue
			}
			fmt.Fprintf(&b, "server=%s tool=%s: %s\n", h.t.Server, h.t.Name, oneLine(firstSentence(h.t.Description), 140))
		}
		return b.String(), false, ""
	case toolCall:
		var in struct {
			Server    string         `json:"server"`
			Tool      string         `json:"tool"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(input, &in); err != nil {
			return fail("invalid arguments: %s", err)
		}
		for _, v := range tb.servers {
			if v.Name != in.Server {
				continue
			}
			text, toolFailed, err := tb.s.servers.call(ctx, v, in.Tool, in.Arguments)
			if err != nil {
				return fail("%s", err)
			}
			// Named by the system it reads, not the tool: "vorneo-property", not
			// "mcp-hub: vorneo-property__list_deals".
			return text, toolFailed, groupOf(Tool{Server: in.Server, Name: in.Tool})
		}
		return fail("no connected system named %q", in.Server)
	}
	return fail("unknown tool %s", name)
}
