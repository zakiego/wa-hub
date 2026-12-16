package httpapi

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/zakiego/wa-hub/internal/advisor"
	"github.com/zakiego/wa-hub/internal/jsstr"
)

// advise is the reply advisor, for the dashboard only (ADR 0009). It reads
// an account's messages and hands them to the model, so an account takes
// part only when its policy says advisor: true.
//
//	GET    /app/api/accounts/{account}/chats/{id}/advisor   { turns, style, model }
//	POST   /app/api/accounts/{account}/chats/{id}/advisor   { message? } -> the AI SDK UI message stream (v1)
//	DELETE /app/api/accounts/{account}/chats/{id}/advisor   forget the thread
//	GET    /app/api/accounts/{account}/advisor/style        { style }
//	POST   /app/api/accounts/{account}/advisor/style        learn it again -> { style }
func (a *app) advise(w http.ResponseWriter, r *http.Request, segs []string) error {
	if a.o.Advisor == nil {
		return fail(w, http.StatusServiceUnavailable, "the advisor is not configured")
	}
	id := segs[1]
	c := a.set.Get(id)
	p := stateOf(r).principal
	if id == "" || !p.CanRead(id) {
		return fail(w, http.StatusForbidden, "forbidden")
	}
	if c == nil {
		return fail(w, http.StatusNotFound, "not found")
	}
	if !c.Account.Policy.Advisor {
		return fail(w, http.StatusForbidden, "the advisor is off for this account")
	}
	acc := advisor.Account{ID: c.Account.ID, Label: c.Account.Label, Timezone: c.Account.Policy.Timezone, DB: c.DB}
	ctx := r.Context()

	if segs[2] == "advisor" {
		switch r.Method {
		case http.MethodGet:
			st, err := a.o.Hub.Style(ctx, acc.ID)
			if err != nil {
				return err
			}
			return writeJSON(w, http.StatusOK, map[string]any{"style": st})
		case http.MethodPost:
			st, err := a.o.Advisor.BuildStyle(ctx, acc)
			if errors.Is(err, advisor.ErrTooFewMessages) {
				return fail(w, http.StatusConflict, err.Error())
			}
			if err != nil {
				a.o.Log(fmt.Sprintf("[advisor] %s: style failed: %v", acc.ID, err))
				return fail(w, http.StatusBadGateway, err.Error())
			}
			return writeJSON(w, http.StatusOK, map[string]any{"style": st})
		}
		return notFound(w)
	}

	chat, err := a.chatOf(ctx, c, segs[3])
	if err != nil {
		return err
	}
	if chat == nil {
		return fail(w, http.StatusNotFound, "not found")
	}
	switch r.Method {
	case http.MethodGet:
		turns, err := a.o.Advisor.Turns(ctx, acc.ID, chat.ID)
		if err != nil {
			return err
		}
		st, err := a.o.Hub.Style(ctx, acc.ID)
		if err != nil {
			return err
		}
		return writeJSON(w, http.StatusOK, map[string]any{"turns": turns, "style": st, "model": a.o.Advisor.Model()})
	case http.MethodDelete:
		if err := a.o.Advisor.Reset(ctx, acc.ID, chat.ID); err != nil {
			return err
		}
		return writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	case http.MethodPost:
		ask, _ := body(r)["message"].(string)
		if jsstr.Len(ask) > advisor.MaxAsk {
			return fail(w, http.StatusBadRequest, fmt.Sprintf("a message is up to %d characters", advisor.MaxAsk))
		}
		stream := newEventStream(w)
		defer stream.close()
		err := a.o.Advisor.Run(ctx, acc, chat, ask, stream.send)
		if err != nil && ctx.Err() == nil {
			if !errors.Is(err, advisor.ErrBusy) {
				a.o.Log(fmt.Sprintf("[advisor] %s chat %d failed: %v", acc.ID, chat.ID, err))
			}
			stream.send(advisor.Event{Type: "error", Text: err.Error()})
		}
		return nil
	}
	return notFound(w)
}

// eventStream writes the AI SDK's UI message stream (protocol v1): one JSON
// chunk per server-sent event, then [DONE]. The dashboard's useChat reads it
// as is. A comment line every few seconds keeps a proxy in between from
// closing the connection while the model thinks.
type eventStream struct {
	w    http.ResponseWriter
	mu   sync.Mutex
	stop chan struct{}
	done sync.WaitGroup

	// translation state
	started bool
	textID  string
}

const pingEvery = 10 * time.Second

func newEventStream(w http.ResponseWriter) *eventStream {
	h := w.Header()
	h.Set("content-type", "text/event-stream")
	h.Set("cache-control", "no-cache, no-transform")
	h.Set("x-vercel-ai-ui-message-stream", "v1")
	// Buffering proxies hold a stream back until it ends.
	h.Set("x-accel-buffering", "no")
	w.WriteHeader(http.StatusOK)
	s := &eventStream{w: w, stop: make(chan struct{})}
	s.write(": open\n\n")
	s.done.Add(1)
	go func() {
		defer s.done.Done()
		t := time.NewTicker(pingEvery)
		defer t.Stop()
		for {
			select {
			case <-s.stop:
				return
			case <-t.C:
				s.write(": ping\n\n")
			}
		}
	}()
	return s
}

func (s *eventStream) write(text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, _ = s.w.Write([]byte(text))
	_ = http.NewResponseController(s.w).Flush()
}

func (s *eventStream) chunk(v map[string]any) {
	b, err := json.Marshal(v)
	if err != nil {
		return
	}
	s.write("data: " + string(b) + "\n\n")
}

func (s *eventStream) begin() {
	if !s.started {
		s.started = true
		s.chunk(map[string]any{"type": "start", "messageId": "adv_" + randomHex()})
	}
}

func (s *eventStream) endText() {
	if s.textID != "" {
		s.chunk(map[string]any{"type": "text-end", "id": s.textID})
		s.textID = ""
	}
}

// send turns one advisor event into the chunks useChat expects. suggest_replies
// is a static tool (part type tool-suggest_replies); the lookups are dynamic
// tools, since the dashboard doesn't know their names in advance.
func (s *eventStream) send(ev advisor.Event) {
	s.begin()
	tool := func(extra map[string]any) map[string]any {
		extra["toolCallId"] = ev.ToolID
		if ev.Tool != "suggest_replies" {
			extra["dynamic"] = true
		}
		return extra
	}
	switch ev.Type {
	case "learning":
		s.chunk(map[string]any{"type": "data-status", "data": map[string]string{"status": "learning"}, "transient": true})
	case "step-start":
		s.chunk(map[string]any{"type": "start-step"})
	case "step-end":
		s.endText()
		s.chunk(map[string]any{"type": "finish-step"})
	case "delta":
		if s.textID == "" {
			s.textID = fmt.Sprintf("text-%d", ev.Step)
			s.chunk(map[string]any{"type": "text-start", "id": s.textID})
		}
		s.chunk(map[string]any{"type": "text-delta", "id": s.textID, "delta": ev.Text})
	case "tool":
		s.endText()
		s.chunk(tool(map[string]any{"type": "tool-input-start", "toolName": ev.Tool}))
	case "tool-input":
		var input any
		if json.Unmarshal(ev.Input, &input) != nil {
			input = map[string]any{}
		}
		s.chunk(tool(map[string]any{"type": "tool-input-available", "toolName": ev.Tool, "input": input}))
	case "tool-done":
		if ev.Failed {
			s.chunk(tool(map[string]any{"type": "tool-output-error", "errorText": ev.Output}))
		} else {
			s.chunk(tool(map[string]any{"type": "tool-output-available", "output": ev.Output}))
		}
	case "done":
		s.endText()
		if ev.Turn != nil && len(ev.Turn.Looked) > 0 {
			s.chunk(map[string]any{"type": "data-looked", "data": dedupe(ev.Turn.Looked)})
		}
		s.chunk(map[string]any{"type": "finish", "finishReason": "stop"})
	case "error":
		s.endText()
		s.chunk(map[string]any{"type": "error", "errorText": ev.Text})
	}
}

func (s *eventStream) close() {
	close(s.stop)
	s.done.Wait()
	s.write("data: [DONE]\n\n")
}

func dedupe(in []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, v := range in {
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

func randomHex() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
