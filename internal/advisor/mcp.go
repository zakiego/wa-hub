package advisor

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/zakiego/wa-hub/internal/hubdb"
)

// The advisor as an MCP client: the servers a person added on the
// Connections page, read for context about who is writing and what about.
//
// Read-only unless a person says otherwise. A server's tool reaches the
// model only when the server marks it read-only (readOnlyHint), or when the
// server's "allow write" switch is on. The check runs when tools are listed
// and again when one is called, so a tool the model was never shown can't be
// called by guessing its name.

const (
	// toolsTTLMs is how long a server's tool list is kept.
	toolsTTLMs int64 = 5 * 60_000
	// connectTimeout bounds the handshake and one tool list.
	connectTimeout = 20 * time.Second
	// callTimeout bounds one tool call.
	callTimeout = 45 * time.Second
	// maxResult is the most text one tool call hands the model.
	maxResult = 24_000
)

// Tool is one tool of a connected server, as the model may see it.
type Tool struct {
	Server      string `json:"server"`
	Name        string `json:"name"`
	Description string `json:"description"`
	ReadOnly    bool   `json:"readOnly"`
	// OpenWorld is a tool the server says reaches outside itself.
	OpenWorld bool `json:"openWorld"`
	Schema    any  `json:"inputSchema,omitempty"`
}

type headerRT struct {
	auth string
	next http.RoundTripper
}

func (h headerRT) RoundTrip(r *http.Request) (*http.Response, error) {
	if h.auth != "" {
		r = r.Clone(r.Context())
		r.Header.Set("Authorization", h.auth)
	}
	return h.next.RoundTrip(r)
}

// authValue is the Authorization header for what a person pasted: a bare
// token becomes a bearer token.
func authValue(s string) string {
	s = strings.TrimSpace(s)
	if s == "" || strings.Contains(s, " ") {
		return s
	}
	return "Bearer " + s
}

type cachedTools struct {
	key   string
	at    int64
	tools []Tool
}

type servers struct {
	transport http.RoundTripper
	now       func() int64

	mu    sync.Mutex
	cache map[string]cachedTools
}

func (p *servers) dial(ctx context.Context, v hubdb.Server) (*mcp.ClientSession, error) {
	ctx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()
	next := p.transport
	if next == nil {
		next = http.DefaultTransport
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "wa-hub-advisor", Version: "1.0.0"}, nil)
	return client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:             v.URL,
		HTTPClient:           &http.Client{Transport: headerRT{authValue(v.AuthHeader), next}},
		DisableStandaloneSSE: true,
		MaxRetries:           -1,
	}, nil)
}

// all lists every tool the server has, read-only or not.
func (p *servers) all(ctx context.Context, v hubdb.Server) ([]Tool, error) {
	key := v.URL + "\x00" + v.AuthHeader
	p.mu.Lock()
	c, ok := p.cache[v.Name]
	p.mu.Unlock()
	if ok && c.key == key && p.now()-c.at < toolsTTLMs {
		return c.tools, nil
	}
	s, err := p.dial(ctx, v)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	lctx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()
	var out []Tool
	cursor := ""
	for {
		res, err := s.ListTools(lctx, &mcp.ListToolsParams{Cursor: cursor})
		if err != nil {
			return nil, err
		}
		for _, t := range res.Tools {
			out = append(out, Tool{
				Server:      v.Name,
				Name:        t.Name,
				Description: t.Description,
				ReadOnly:    t.Annotations != nil && t.Annotations.ReadOnlyHint,
				OpenWorld:   t.Annotations != nil && t.Annotations.OpenWorldHint != nil && *t.Annotations.OpenWorldHint,
				Schema:      t.InputSchema,
			})
		}
		if cursor = res.NextCursor; cursor == "" {
			break
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	p.mu.Lock()
	if p.cache == nil {
		p.cache = map[string]cachedTools{}
	}
	p.cache[v.Name] = cachedTools{key: key, at: p.now(), tools: out}
	p.mu.Unlock()
	return out, nil
}

// allowed is the tools of v the model may use.
func (p *servers) allowed(ctx context.Context, v hubdb.Server) ([]Tool, error) {
	all, err := p.all(ctx, v)
	if err != nil {
		return nil, err
	}
	out := make([]Tool, 0, len(all))
	for _, t := range all {
		if t.ReadOnly || (v.AllowWrite && !reachesPeople(t)) {
			out = append(out, t)
		}
	}
	return out, nil
}

// sendLike matches tool names that message someone.
var sendLike = regexp.MustCompile(`(?i)(^|[_\-.])(send|reply|message|post|email|mail|sms|notify|broadcast|publish|tweet|dm)([_\-.]|$)`)

// reachesPeople says whether a tool that writes could reach a person: the
// server marks it open-world, or its name says it sends. The advisor never
// runs one, whatever the server's switch says: nothing it does may send
// without the owner's own keypress (ADR 0009).
func reachesPeople(t Tool) bool {
	if t.ReadOnly {
		return false
	}
	name := t.Name
	if i := strings.Index(name, "__"); i >= 0 {
		name = name[i+2:]
	}
	return t.OpenWorld || sendLike.MatchString(name)
}

// forget drops a server's cached tool list.
func (p *servers) forget(name string) {
	p.mu.Lock()
	delete(p.cache, name)
	p.mu.Unlock()
}

// call runs one tool. text is what the tool answered, cut at maxResult;
// failed says the tool itself reported an error.
func (p *servers) call(ctx context.Context, v hubdb.Server, name string, args map[string]any) (text string, failed bool, err error) {
	tools, err := p.allowed(ctx, v)
	if err != nil {
		return "", false, err
	}
	found := false
	for _, t := range tools {
		found = found || t.Name == name
	}
	if !found {
		return "", false, fmt.Errorf("%s has no tool %q that is allowed here", v.Name, name)
	}
	s, err := p.dial(ctx, v)
	if err != nil {
		return "", false, err
	}
	defer s.Close()
	cctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	if args == nil {
		args = map[string]any{}
	}
	res, err := s.CallTool(cctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		return "", false, err
	}
	var parts []string
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			parts = append(parts, tc.Text)
		}
	}
	text = strings.Join(parts, "\n")
	if text == "" && res.StructuredContent != nil {
		if b, err := json.Marshal(res.StructuredContent); err == nil {
			text = string(b)
		}
	}
	if text == "" {
		text = "(no text in the answer)"
	}
	return clip(text, maxResult), res.IsError, nil
}

// clip cuts s to at most n bytes on a character boundary, and says so.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && (s[cut]&0xC0) == 0x80 {
		cut--
	}
	return s[:cut] + fmt.Sprintf("\n… (cut: %d more characters)", len(s)-cut)
}

// Probe connects to a server and counts its tools: all of them, and the ones
// it marks read-only.
func (s *Service) Probe(ctx context.Context, v hubdb.Server) (total, readOnly int, err error) {
	s.servers.forget(v.Name)
	tools, err := s.servers.all(ctx, v)
	if err != nil {
		return 0, 0, err
	}
	for _, t := range tools {
		if t.ReadOnly {
			readOnly++
		}
	}
	return len(tools), readOnly, nil
}
