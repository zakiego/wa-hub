package advisor

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/zakiego/wa-hub/internal/db"
	"github.com/zakiego/wa-hub/internal/queries"
)

// What the model is shown about a chat, rebuilt on every request since the
// chat moves: who it is, the conversation as it stands, what waits for an
// answer, and how the owner answered similar messages elsewhere.

const (
	// transcriptSize is how many of the newest messages are shown.
	transcriptSize = 80
	// bodyLimit cuts one long message in a transcript.
	bodyLimit = 1500
	// similarLimit is how many past exchanges are shown.
	similarLimit = 6
	// replyWindowMs is how long after a message the owner's next texts count
	// as its answer.
	replyWindowMs int64 = 12 * 3_600_000
)

// Account is one account the advisor reads.
type Account struct {
	ID       string
	Label    string
	Timezone string
	DB       db.DB
}

func (a Account) zone() *time.Location {
	if loc, err := time.LoadLocation(a.Timezone); err == nil {
		return loc
	}
	return time.UTC
}

// chatName is the best name there is for a chat.
func chatName(c *queries.ChatItem) string {
	for _, p := range []*string{c.SavedName, c.ProfileName, c.Title} {
		if p != nil && strings.TrimSpace(*p) != "" {
			return strings.TrimSpace(*p)
		}
	}
	if c.WaID != nil && *c.WaID != "" {
		return "+" + *c.WaID
	}
	return "Unknown"
}

func kindOf(c *queries.ChatItem) string {
	if c.Kind != nil {
		return *c.Kind
	}
	return "dm"
}

func oneLine(s string, limit int) string {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) <= limit {
		return s
	}
	r := []rune(s)
	return string(r[:limit]) + "…"
}

var mediaWords = map[string]string{
	"image": "photo", "video": "video", "audio": "audio", "document": "file", "sticker": "sticker",
	"location": "location", "contacts": "contact card", "poll": "poll", "interactive": "button message",
}

// line is one message as the model reads it, "" for what carries no words
// (reactions, system notices, revoked messages).
func line(m queries.MessageItem, them string, group bool, loc *time.Location) string {
	if m.Type == "reaction" || m.Type == "system" || m.RevokedAt != nil {
		return ""
	}
	who := "Me"
	if m.Direction != "out" {
		who = them
		if group {
			who = "Someone"
			if m.SenderName != nil && *m.SenderName != "" {
				who = *m.SenderName
			}
		}
	}
	var parts []string
	if m.Media != nil || (m.Type != "text" && m.Body == nil) {
		word := mediaWords[m.Type]
		if m.Media != nil {
			word = mediaWords[m.Media.Kind]
			if m.Media.VoiceNote {
				word = "voice note"
			}
		}
		if word == "" {
			word = m.Type
		}
		parts = append(parts, "["+word+"]")
	}
	if m.Body != nil && strings.TrimSpace(*m.Body) != "" {
		parts = append(parts, oneLine(*m.Body, bodyLimit))
	}
	if len(parts) == 0 {
		return ""
	}
	text := strings.Join(parts, " ")
	if m.Quoted != nil && m.Quoted.Body != nil && *m.Quoted.Body != "" {
		text += fmt.Sprintf(" (replying to: %q)", oneLine(strings.ReplaceAll(*m.Quoted.Body, "\n", " "), 80))
	}
	at := time.UnixMilli(m.SentAt).In(loc).Format("2 Jan 15:04")
	return fmt.Sprintf("[%s] %s: %s", at, who, text)
}

// transcript is the chat's newest messages, oldest first, and the lines from
// the other side that came after the owner's last one. basis is the words to
// search other chats with: what waits, else the last few messages.
func transcript(msgs []queries.MessageItem, them string, group bool, loc *time.Location) (all, waiting []string, basis string) {
	lastOut := -1
	for i, m := range msgs {
		if m.Direction == "out" && m.Type != "reaction" && m.RevokedAt == nil {
			lastOut = i
		}
	}
	var asked, recent []string
	for i, m := range msgs {
		l := line(m, them, group, loc)
		if l == "" {
			continue
		}
		all = append(all, l)
		body := ""
		if m.Body != nil {
			body = *m.Body
		}
		recent = append(recent, body)
		if i > lastOut && m.Direction != "out" {
			waiting = append(waiting, l)
			asked = append(asked, body)
		}
	}
	if len(asked) == 0 && len(recent) > 3 {
		asked = recent[len(recent)-3:]
	}
	return all, waiting, strings.Join(asked, "\n")
}

// Words too common to find anything by, in the languages the owner writes.
var stopwords = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`yang untuk dengan dari tidak akan sudah saya kamu anda mereka kita kami bisa juga atau
		karena kalau tapi tetapi seperti pada dalam adalah sama lagi masih belum nanti kapan dimana bagaimana kenapa apakah
		terima kasih maaf mohon tolong selamat pagi siang sore malam assalamualaikum waalaikumsalam halo hallo
		gimana gitu kayak udah belom nggak engga enggak banget dong deh sih nih tuh aja saja mau ingin perlu harus boleh
		this that with from have will would could should about there their what when where which while thanks thank please
		hello your yours they them then than just like been were being into also very some more`) {
		stopwords[w] = true
	}
}

// keywords picks the words of text worth searching for: the longest distinct
// ones that aren't stopwords, at most n.
func keywords(text string, n int) []string {
	seen := map[string]bool{}
	var words []string
	for _, w := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		if utf8.RuneCountInString(w) < 4 || stopwords[w] || seen[w] {
			continue
		}
		seen[w] = true
		words = append(words, w)
	}
	sort.SliceStable(words, func(i, j int) bool { return len(words[i]) > len(words[j]) })
	if len(words) > n {
		words = words[:n]
	}
	return words
}

// exchange is a message someone sent the owner once, and what the owner
// answered.
type exchange struct {
	chat    string
	kind    string
	asked   string
	replies []string
	at      int64
}

// similar finds past messages to the owner, in other chats, that share words
// with text, each with the owner's answer. It is how the advisor learns from
// every chat and not just this one. Best matches first.
func similar(ctx context.Context, acc Account, chatID int64, text string) ([]exchange, error) {
	words := keywords(text, 8)
	if len(words) == 0 {
		return nil, nil
	}
	quoted := make([]string, len(words))
	for i, w := range words {
		quoted[i] = `"` + strings.ReplaceAll(w, `"`, `""`) + `"`
	}
	rows, err := acc.DB.All(ctx,
		`SELECT m.id, m.chat_id, m.body, m.sent_at
     FROM messages_fts JOIN messages m ON m.id = messages_fts.rowid
     WHERE messages_fts MATCH ? AND m.account_id = ? AND m.direction = 'in' AND m.chat_id != ?
       AND m.revoked_at IS NULL AND m.type = 'text'
     ORDER BY rank LIMIT 24`,
		strings.Join(quoted, " OR "), acc.ID, chatID)
	if err != nil {
		return nil, err
	}
	var out []exchange
	chats := map[int64]*queries.ChatItem{}
	used := map[int64]int{}
	for _, r := range rows {
		if len(out) >= similarLimit {
			break
		}
		cid := db.Int(r, "chat_id")
		// Two from one chat at most, so one long thread doesn't fill the list.
		if used[cid] >= 2 {
			continue
		}
		at := db.Int(r, "sent_at")
		answers, err := acc.DB.All(ctx,
			`SELECT body FROM messages
       WHERE chat_id = ? AND direction = 'out' AND type = 'text' AND body IS NOT NULL AND revoked_at IS NULL
         AND sent_at > ? AND sent_at <= ?
       ORDER BY sent_at LIMIT 3`, cid, at, at+replyWindowMs)
		if err != nil {
			return nil, err
		}
		if len(answers) == 0 {
			continue
		}
		c, seen := chats[cid]
		if !seen {
			if c, err = queries.GetChat(ctx, acc.DB, acc.ID, cid); err != nil {
				return nil, err
			}
			chats[cid] = c
		}
		if c == nil {
			continue
		}
		ex := exchange{chat: chatName(c), kind: kindOf(c), asked: oneLine(db.Str(r, "body"), 400), at: at}
		for _, a := range answers {
			ex.replies = append(ex.replies, oneLine(db.Str(a, "body"), 400))
		}
		used[cid]++
		out = append(out, ex)
	}
	return out, nil
}

// brief is the first thing the model reads on a request: the chat as it
// stands now.
func brief(ctx context.Context, acc Account, chat *queries.ChatItem, now int64) (string, error) {
	loc := acc.zone()
	page, err := queries.ChatMessages(ctx, acc.DB, chat.ID, queries.PageOptions{Limit: transcriptSize})
	if err != nil {
		return "", err
	}
	events, err := queries.ChatEvents(ctx, acc.DB, chat.ID)
	if err != nil {
		return "", err
	}
	name := chatName(chat)
	group := kindOf(chat) == "group"
	all, waiting, basis := transcript(page.Messages, name, group, loc)

	var b strings.Builder
	fmt.Fprintf(&b, "<chat>\nName: %s\nKind: %s\n", name, map[bool]string{true: "group", false: "one-to-one"}[group])
	if chat.WaID != nil && *chat.WaID != "" {
		fmt.Fprintf(&b, "Number: +%s\n", *chat.WaID)
	}
	if chat.SavedName == nil || *chat.SavedName == "" {
		b.WriteString("Not in my contacts.\n")
	}
	for _, e := range events {
		if e.Kind == "note" && e.Body != nil {
			fmt.Fprintf(&b, "My note on this chat: %s\n", oneLine(*e.Body, 500))
		}
	}
	fmt.Fprintf(&b, "Now: %s\n</chat>\n\n", time.UnixMilli(now).In(loc).Format("Mon 2 Jan 2006 15:04 MST"))

	b.WriteString("<transcript>\n")
	if page.HasOlder {
		b.WriteString("(older messages not shown; read_chat has them)\n")
	}
	if len(all) == 0 {
		b.WriteString("(no messages with text yet)\n")
	}
	for _, l := range all {
		b.WriteString(l + "\n")
	}
	b.WriteString("</transcript>\n\n")

	if len(waiting) > 0 {
		b.WriteString("<waiting_for_my_reply>\n")
		for _, l := range waiting {
			b.WriteString(l + "\n")
		}
		b.WriteString("</waiting_for_my_reply>\n\n")
	} else {
		b.WriteString("<waiting_for_my_reply>\nNothing: the last message is mine, or there is none.\n</waiting_for_my_reply>\n\n")
	}

	past, err := similar(ctx, acc, chat.ID, basis)
	if err != nil {
		return "", err
	}
	if len(past) > 0 {
		b.WriteString("<how_i_answered_similar_messages_in_other_chats>\n")
		for _, ex := range past {
			fmt.Fprintf(&b, "%s (%s, %s) wrote: %s\n", ex.chat, ex.kind, time.UnixMilli(ex.at).In(loc).Format("Jan 2006"), strings.ReplaceAll(ex.asked, "\n", " / "))
			for _, r := range ex.replies {
				fmt.Fprintf(&b, "  I answered: %s\n", strings.ReplaceAll(r, "\n", " / "))
			}
		}
		b.WriteString("</how_i_answered_similar_messages_in_other_chats>\n")
	}
	return b.String(), nil
}
