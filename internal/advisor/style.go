package advisor

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"

	"github.com/zakiego/wa-hub/internal/db"
	"github.com/zakiego/wa-hub/internal/hubdb"
	"github.com/zakiego/wa-hub/internal/queries"
)

// How the advisor learns the way an account's owner writes: it reads a wide
// sample of what they sent, across chats and across time, and has the model
// write a guide a ghostwriter could follow. The guide is kept in hub.db and
// goes into every request's system prompt. It is one of three sources: the
// chat's own transcript and the answers to similar messages elsewhere
// (context.go) are read fresh each time.

const (
	// styleRecent and styleOlder are how many of the owner's texts are
	// sampled: the newest, and a spread over everything before them.
	styleRecent = 2500
	styleOlder  = 1500
	// stylePerChat keeps one busy chat from being the whole sample.
	stylePerChat = 90
	// styleChars is the most sample text handed to the model.
	styleChars = 160_000
	// styleMin is the fewest messages worth learning from.
	styleMin = 30
)

// ErrTooFewMessages is an account with too little sent to learn from.
var ErrTooFewMessages = errors.New("too few sent messages to learn from yet")

type sample struct {
	chatID int64
	body   string
	at     int64
}

const sentWhere = `account_id = ? AND direction = 'out' AND type = 'text' AND body IS NOT NULL AND revoked_at IS NULL AND length(body) > 1`

// sentCount is how many texts the owner sent.
func sentCount(ctx context.Context, acc Account) (int64, error) {
	r, err := acc.DB.Get(ctx, `SELECT count(*) AS n FROM messages WHERE `+sentWhere, acc.ID)
	return db.Int(r, "n"), err
}

// samples reads the owner's texts: the newest styleRecent, and styleOlder
// spread evenly over the rest. total is how many there are in all.
func samples(ctx context.Context, acc Account) (out []sample, total int64, err error) {
	const where = sentWhere
	if total, err = sentCount(ctx, acc); err != nil {
		return nil, 0, err
	}
	rows, err := acc.DB.All(ctx, `SELECT id, chat_id, body, sent_at FROM messages WHERE `+where+` ORDER BY sent_at DESC LIMIT ?`, acc.ID, styleRecent)
	if err != nil {
		return nil, 0, err
	}
	if rest := total - int64(len(rows)); rest > 0 && len(rows) > 0 {
		// Every step-th of the older ones, so the sample reaches back to the
		// first message without reading them all.
		step := max(rest/styleOlder, 1)
		oldest := db.Int(rows[len(rows)-1], "sent_at")
		older, err := acc.DB.All(ctx,
			`SELECT id, chat_id, body, sent_at FROM (
         SELECT id, chat_id, body, sent_at, row_number() OVER (ORDER BY sent_at DESC) AS rn
         FROM messages WHERE `+where+` AND sent_at < ?
       ) WHERE rn % ? = 0 LIMIT ?`, acc.ID, oldest, step, styleOlder)
		if err != nil {
			return nil, 0, err
		}
		rows = append(rows, older...)
	}
	for _, r := range rows {
		out = append(out, sample{chatID: db.Int(r, "chat_id"), body: db.Str(r, "body"), at: db.Int(r, "sent_at")})
	}
	return out, total, nil
}

// corpus lays the sample out by chat, biggest chats first, newest message
// first inside each. used is how many messages made it in.
func corpus(ctx context.Context, acc Account, all []sample) (text string, used int, err error) {
	byChat := map[int64][]sample{}
	var order []int64
	for _, m := range all {
		if _, ok := byChat[m.chatID]; !ok {
			order = append(order, m.chatID)
		}
		if len(byChat[m.chatID]) < stylePerChat {
			byChat[m.chatID] = append(byChat[m.chatID], m)
		}
	}
	loc := acc.zone()
	var b strings.Builder
	for _, id := range order {
		if b.Len() >= styleChars {
			break
		}
		c, err := queries.GetChat(ctx, acc.DB, acc.ID, id)
		if err != nil {
			return "", 0, err
		}
		if c == nil {
			continue
		}
		msgs := byChat[id]
		fmt.Fprintf(&b, "\n## To %s (%s), %d messages, %s to %s\n", chatName(c), kindOf(c), len(msgs),
			time.UnixMilli(msgs[len(msgs)-1].at).In(loc).Format("Jan 2006"), time.UnixMilli(msgs[0].at).In(loc).Format("Jan 2006"))
		for _, m := range msgs {
			if b.Len() >= styleChars {
				break
			}
			b.WriteString("- " + strings.ReplaceAll(oneLine(m.body, 600), "\n", " ⏎ ") + "\n")
			used++
		}
	}
	return b.String(), used, nil
}

const stylePrompt = `Below are WhatsApp messages written by one person, the owner of this account, grouped by who they were sent to. "⏎" marks a line break inside one message.

Write the guide a ghostwriter would need to draft messages that this person's contacts could not tell apart from the real thing. Work only from the evidence: quote their actual words, and leave out anything the sample doesn't show.

Cover, in this order:

1. Languages: which ones they write in, with whom, and how they mix them inside a sentence.
2. Register by audience: how they write to family, close friends, colleagues, clients or customers, and strangers. Name the forms of address and pronouns they pick for each (and the ones they avoid).
3. Shape: how long a message usually is, whether a thought is one message or several short ones, capital letters, punctuation, line breaks.
4. Spelling habits: abbreviations, shortened words, stretched letters, particles and fillers. List the ones they really use, as they spell them.
5. Emoji, stickers-in-words and laughter: which ones, how often, where in the message.
6. Stock moves: how they greet, say yes, say no, thank, apologise, ask for time, ask a favour, follow up, and end a chat. Give their wording for each.
7. Never: things a polite assistant would write that this person never does.

Then add a section "In their own words" with 30 short messages copied exactly from the sample, picked to cover the range above, each tagged with the kind of audience.

Write the guide in English, with every example in the person's own language and spelling. Keep it under 1100 words. No preamble.`

// BuildStyle learns the account's style from its sent messages and stores it.
// Two callers on one account share one build, since each is a paid model call.
func (s *Service) BuildStyle(ctx context.Context, acc Account) (*hubdb.Style, error) {
	s.mu.Lock()
	if f, ok := s.learning[acc.ID]; ok {
		s.mu.Unlock()
		select {
		case <-f.done:
			return f.style, f.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	f := &flight{done: make(chan struct{})}
	s.learning[acc.ID] = f
	s.mu.Unlock()
	f.style, f.err = s.buildStyle(ctx, acc)
	s.mu.Lock()
	delete(s.learning, acc.ID)
	s.mu.Unlock()
	close(f.done)
	return f.style, f.err
}

func (s *Service) buildStyle(ctx context.Context, acc Account) (*hubdb.Style, error) {
	all, total, err := samples(ctx, acc)
	if err != nil {
		return nil, err
	}
	if total < styleMin {
		return nil, ErrTooFewMessages
	}
	text, used, err := corpus(ctx, acc, all)
	if err != nil {
		return nil, err
	}
	msg, err := s.complete(ctx, anthropic.MessageNewParams{
		Model:        anthropic.Model(s.o.Model),
		MaxTokens:    16000,
		OutputConfig: anthropic.OutputConfigParam{Effort: anthropic.OutputConfigEffortMedium},
		Messages: []anthropic.MessageParam{
			anthropic.NewUserMessage(anthropic.NewTextBlock(stylePrompt + "\n\n<messages>" + text + "</messages>")),
		},
	}, nil)
	if err != nil {
		return nil, err
	}
	if msg.StopReason == anthropic.StopReasonRefusal {
		return nil, errors.New("the model declined to read the messages")
	}
	profile := strings.TrimSpace(textOf(msg))
	if profile == "" {
		return nil, errors.New("the model wrote no guide")
	}
	st := hubdb.Style{Profile: profile, Messages: used, Model: s.o.Model, BuiltAt: s.o.Now()}
	if err := s.o.Hub.SaveStyle(ctx, acc.ID, st); err != nil {
		return nil, err
	}
	s.o.Log(fmt.Sprintf("[advisor] %s: learned the writing style from %d of %d sent messages", acc.ID, used, total))
	return &st, nil
}
