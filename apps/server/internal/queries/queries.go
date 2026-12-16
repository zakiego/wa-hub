// Package queries holds the reads behind the inbox API. Each returns plain
// JSON-ready values in the shapes web/src/lib/types.ts and vorneo's Worker
// type. Ported from src/api/queries.ts; the SQL is unchanged.
package queries

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"golang.org/x/text/unicode/norm"

	"github.com/zakiego/wa-hub/internal/db"
	"github.com/zakiego/wa-hub/internal/jsstr"
)

const (
	StaleMs  = 15 * 60_000
	PageSize = 100
)

// Snippet marks: control characters the dashboard turns into <mark>, so
// nothing in a message can be mistaken for markup.
const (
	MarkStart = "\u0002"
	MarkEnd   = "\u0003"
)

// Display name columns for a chat, best first: the phone's contact book, a
// verified business name, what the person calls themselves, then the title.
const nameColumns = `
  (SELECT ct.saved_name FROM contacts ct WHERE ct.account_id = c.account_id
     AND ((c.wa_id IS NOT NULL AND ct.wa_id = c.wa_id) OR (c.lid IS NOT NULL AND ct.lid = c.lid))
     AND ct.saved_name IS NOT NULL LIMIT 1) AS saved_name,
  (SELECT coalesce(ct.verified_name, ct.profile_name) FROM contacts ct WHERE ct.account_id = c.account_id
     AND ((c.wa_id IS NOT NULL AND ct.wa_id = c.wa_id) OR (c.lid IS NOT NULL AND ct.lid = c.lid))
     AND coalesce(ct.verified_name, ct.profile_name) IS NOT NULL LIMIT 1) AS profile_name`

const chatSelect = `
  SELECT c.*, ` + nameColumns + `,
    lm.type AS lm_type, lm.body AS lm_body, lm.direction AS lm_direction, lm.revoked_at AS lm_revoked_at,
    lm.sender_name AS lm_sender_name, lm.sender_jid AS lm_sender_jid, lmd.voice_note AS lm_voice_note
  FROM chats c
  LEFT JOIN messages lm ON lm.id = c.last_message_id
  LEFT JOIN media lmd ON lmd.message_id = lm.id`

// What "Belum dibalas" shows: DMs waiting, not done, not snoozed into the future.
const visibleUnanswered = `c.account_id = ? AND c.kind = 'dm' AND c.needs_reply = 1
  AND (c.state = 'open' OR (c.state = 'snoozed' AND coalesce(c.snoozed_until, 0) <= ?))`

// Preview is a chat's last message, in short.
type Preview struct {
	Type       string  `json:"type"`
	Body       *string `json:"body"`
	Direction  string  `json:"direction"`
	Revoked    bool    `json:"revoked"`
	VoiceNote  bool    `json:"voiceNote"`
	SenderName *string `json:"senderName"`
	SenderJid  *string `json:"senderJid"`
}

// ChatItem is one chat in a list or at the head of a thread.
type ChatItem struct {
	ID              int64    `json:"id"`
	Kind            *string  `json:"kind"`
	Jid             string   `json:"jid"`
	WaID            *string  `json:"waId"`
	Lid             *string  `json:"lid"`
	Title           *string  `json:"title"`
	SavedName       *string  `json:"savedName"`
	ProfileName     *string  `json:"profileName"`
	LastMessageAt   *int64   `json:"lastMessageAt"`
	LastPreview     *Preview `json:"lastPreview"`
	AwaitingSince   *int64   `json:"awaitingSince"`
	NeedsReply      bool     `json:"needsReply"`
	UnansweredCount int64    `json:"unansweredCount"`
	State           string   `json:"state"`
	StateAt         *int64   `json:"stateAt"`
	SnoozedUntil    *int64   `json:"snoozedUntil"`
	// AvatarKey is the profile photo in the bucket (avatars/...), served on
	// /v1/media/; nil for none yet.
	AvatarKey *string `json:"avatarKey"`
}

func str(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case string:
		return x
	case []byte:
		return string(x)
	default:
		return fmt.Sprint(x)
	}
}

func strP(r db.Row, col string) *string {
	v := r[col]
	if v == nil {
		return nil
	}
	s := str(v)
	return &s
}

func one(r db.Row, col string) bool { return db.Int(r, col) == 1 }

func chatItem(r db.Row) ChatItem {
	c := ChatItem{
		ID:              db.Int(r, "id"),
		Kind:            strP(r, "kind"),
		Jid:             str(r["jid"]),
		WaID:            strP(r, "wa_id"),
		Lid:             strP(r, "lid"),
		Title:           strP(r, "title"),
		SavedName:       strP(r, "saved_name"),
		ProfileName:     strP(r, "profile_name"),
		LastMessageAt:   db.IntP(r, "last_message_at"),
		AwaitingSince:   db.IntP(r, "awaiting_since"),
		NeedsReply:      one(r, "needs_reply"),
		UnansweredCount: db.Int(r, "unanswered_count"),
		State:           str(r["state"]),
		StateAt:         db.IntP(r, "state_at"),
		SnoozedUntil:    db.IntP(r, "snoozed_until"),
		AvatarKey:       strP(r, "avatar_key"),
	}
	if r["lm_type"] != nil {
		c.LastPreview = &Preview{
			Type:       str(r["lm_type"]),
			Body:       strP(r, "lm_body"),
			Direction:  str(r["lm_direction"]),
			Revoked:    r["lm_revoked_at"] != nil,
			VoiceNote:  one(r, "lm_voice_note"),
			SenderName: strP(r, "lm_sender_name"),
			SenderJid:  strP(r, "lm_sender_jid"),
		}
	}
	return c
}

func chatItems(rows []db.Row) []ChatItem {
	out := make([]ChatItem, 0, len(rows))
	for _, r := range rows {
		out = append(out, chatItem(r))
	}
	return out
}

// Counts is how many chats each tab holds.
type Counts struct {
	Unanswered int64 `json:"unanswered"`
	Snoozed    int64 `json:"snoozed"`
	All        int64 `json:"all"`
}

func CountsOf(ctx context.Context, q db.Sql, account string, now int64) (Counts, error) {
	var c Counts
	r, err := q.Get(ctx, "SELECT count(*) AS n FROM chats c WHERE "+visibleUnanswered, account, now)
	if err != nil {
		return c, err
	}
	c.Unanswered = db.Int(r, "n")
	if r, err = q.Get(ctx, "SELECT count(*) AS n FROM chats WHERE account_id = ? AND state = 'snoozed' AND snoozed_until > ?", account, now); err != nil {
		return c, err
	}
	c.Snoozed = db.Int(r, "n")
	if r, err = q.Get(ctx, "SELECT count(*) AS n FROM chats WHERE account_id = ? AND last_message_at IS NOT NULL", account); err != nil {
		return c, err
	}
	c.All = db.Int(r, "n")
	return c, nil
}

// ListOptions picks a tab, an order, a filter and a page.
type ListOptions struct {
	Tab    string // unanswered, all or snoozed
	Now    int64
	Limit  int
	Cursor *string
	// Sort is the tab's order: unanswered takes oldest (default), newest or most;
	// all takes recent (default), oldest or name. Anything else is the default.
	Sort string
	// Kind keeps only "dm" or "group" chats; empty keeps both.
	Kind string
	// Late keeps only chats waiting longer than LateMs.
	Late bool
	// Since keeps only waits that began at or after this time (Unix ms), so a
	// caller watching for new waits skips months-old ones. 0 keeps all.
	Since int64
}

// LateMs is how long a chat waits before the dashboard calls it late.
const LateMs = 2 * 3_600_000

// displayName is the name the dashboard shows (chatName in web/src/lib/format.ts).
const displayName = "(CASE WHEN c.kind = 'group' THEN nullif(trim(c.title), '') ELSE coalesce(nullif(trim(saved_name), ''), nullif(trim(profile_name), ''), nullif(trim(c.wa_id), ''), nullif(trim(c.title), '')) END)"

var listOrders = map[string]map[string]string{
	"unanswered": {
		"oldest": "c.awaiting_since ASC, c.id",
		"newest": "c.awaiting_since DESC, c.id DESC",
		"most":   "c.unanswered_count DESC, c.awaiting_since ASC, c.id",
	},
	"all": {
		"oldest": "c.last_message_at ASC, c.id",
		"name":   displayName + " IS NULL, " + displayName + " COLLATE NOCASE, c.id",
	},
}

// filters is the extra WHERE for Kind and Late, and its arguments.
func (o ListOptions) filters() (string, []any) {
	where, args := "", []any{}
	if o.Kind == "dm" || o.Kind == "group" {
		where += " AND c.kind = ?"
		args = append(args, o.Kind)
	}
	if o.Late {
		where += " AND c.needs_reply = 1 AND c.awaiting_since IS NOT NULL AND c.awaiting_since <= ?"
		args = append(args, o.Now-LateMs)
	}
	if o.Since > 0 {
		where += " AND c.awaiting_since IS NOT NULL AND c.awaiting_since >= ?"
		args = append(args, o.Since)
	}
	return where, args
}

// offsetPage is one page ordered by `order`, paged by offset: fine for lists of hundreds.
func offsetPage(ctx context.Context, q db.Sql, where string, args []any, order string, limit int, cursor string) ([]ChatItem, *string, error) {
	offset := int64(0)
	if v, ok := Num(cursor); ok && v > 0 {
		offset = int64(v)
	}
	rows, err := q.All(ctx, chatSelect+" WHERE "+where+" ORDER BY "+order+" LIMIT ? OFFSET ?", append(args, limit+1, offset)...)
	if err != nil {
		return nil, nil, err
	}
	var next *string
	if len(rows) > limit {
		s := fmt.Sprint(offset + int64(limit))
		next = &s
		rows = rows[:limit]
	}
	return chatItems(rows), next, nil
}

// ListChats is one page of a tab and the cursor of the next, or nil.
func ListChats(ctx context.Context, q db.Sql, account string, o ListOptions) ([]ChatItem, *string, error) {
	limit := min(max(o.Limit, 1), 100)
	cursor := ""
	if o.Cursor != nil {
		cursor = *o.Cursor
	}
	extra, extraArgs := o.filters()
	switch o.Tab {
	case "unanswered":
		// Oldest wait first by default, as a queue. Offset paging is fine for a queue of tens.
		order, ok := listOrders["unanswered"][o.Sort]
		if !ok {
			order = listOrders["unanswered"]["oldest"]
		}
		return offsetPage(ctx, q, visibleUnanswered+extra, append([]any{account, o.Now}, extraArgs...), order, limit, cursor)
	case "snoozed":
		rows, err := q.All(ctx, chatSelect+` WHERE c.account_id = ? AND c.state = 'snoozed' AND c.snoozed_until > ?`+extra+` ORDER BY c.snoozed_until LIMIT ?`,
			append(append([]any{account, o.Now}, extraArgs...), limit)...)
		if err != nil {
			return nil, nil, err
		}
		return chatItems(rows), nil, nil
	}
	if order, ok := listOrders["all"][o.Sort]; ok {
		return offsetPage(ctx, q, "c.account_id = ? AND c.last_message_at IS NOT NULL"+extra, append([]any{account}, extraArgs...), order, limit, cursor)
	}
	// Newest first, keyset paging on (last_message_at, id).
	parts := strings.Split(cursor, ":")
	t, tok := Num(parts[0])
	var id float64
	idOK := false
	if len(parts) > 1 {
		id, idOK = Num(parts[1])
	}
	args := append([]any{account}, extraArgs...)
	where := extra
	if tok && idOK && t != 0 && id != 0 {
		where += " AND (c.last_message_at < ? OR (c.last_message_at = ? AND c.id < ?))"
		args = append(args, numArg(t), numArg(t), numArg(id))
	}
	args = append(args, limit+1)
	rows, err := q.All(ctx, chatSelect+` WHERE c.account_id = ? AND c.last_message_at IS NOT NULL `+where+`
     ORDER BY c.last_message_at DESC, c.id DESC LIMIT ?`, args...)
	if err != nil {
		return nil, nil, err
	}
	more := len(rows) > limit
	if more {
		rows = rows[:limit]
	}
	var next *string
	if more && len(rows) > 0 {
		last := rows[len(rows)-1]
		s := str(last["last_message_at"]) + ":" + str(last["id"])
		next = &s
	}
	return chatItems(rows), next, nil
}

// numArg binds a JS number: an integer as int64, anything else as float64.
func numArg(v float64) any {
	if v == float64(int64(v)) {
		return int64(v)
	}
	return v
}

func GetChat(ctx context.Context, q db.Sql, account string, id int64) (*ChatItem, error) {
	r, err := q.Get(ctx, chatSelect+" WHERE c.account_id = ? AND c.id = ?", account, id)
	if err != nil || r == nil {
		return nil, err
	}
	c := chatItem(r)
	return &c, nil
}

// MediaItem is a message's attachment.
type MediaItem struct {
	ID        int64   `json:"id"`
	Kind      string  `json:"kind"`
	Mime      *string `json:"mime"`
	Bytes     *int64  `json:"bytes"`
	Filename  *string `json:"filename"`
	Seconds   *int64  `json:"seconds"`
	Width     *int64  `json:"width"`
	Height    *int64  `json:"height"`
	VoiceNote bool    `json:"voiceNote"`
	Status    string  `json:"status"`
	ObjectKey *string `json:"objectKey"`
}

// Quoted is the message a reply quotes. ID, Type and the rest are nil when
// the quoted message isn't in the archive.
type Quoted struct {
	WaMessageID string  `json:"waMessageId"`
	ID          *int64  `json:"id"`
	Body        *string `json:"body"`
	Type        *string `json:"type"`
	Direction   *string `json:"direction"`
	Filename    *string `json:"filename"`
}

// Reaction is one sender's latest reaction to a message.
type Reaction struct {
	Emoji      string  `json:"emoji"`
	FromMe     bool    `json:"fromMe"`
	SenderName *string `json:"senderName"`
}

// MessageItem is one message in a thread.
type MessageItem struct {
	ID           int64      `json:"id"`
	WaMessageID  string     `json:"waMessageId"`
	Direction    string     `json:"direction"`
	Origin       string     `json:"origin"`
	SenderJid    *string    `json:"senderJid"`
	SenderName   *string    `json:"senderName"`
	Type         string     `json:"type"`
	Body         *string    `json:"body"`
	OriginalBody *string    `json:"originalBody"`
	EditedAt     *int64     `json:"editedAt"`
	RevokedAt    *int64     `json:"revokedAt"`
	SentAt       int64      `json:"sentAt"`
	Quoted       *Quoted    `json:"quoted"`
	Media        *MediaItem `json:"media"`
	Reactions    []Reaction `json:"reactions"`
}

func messageItem(r db.Row) MessageItem {
	m := MessageItem{
		ID:           db.Int(r, "id"),
		WaMessageID:  str(r["wa_message_id"]),
		Direction:    str(r["direction"]),
		Origin:       str(r["origin"]),
		SenderJid:    strP(r, "sender_jid"),
		SenderName:   strP(r, "sender_saved_name"),
		Type:         str(r["type"]),
		Body:         strP(r, "body"),
		OriginalBody: strP(r, "original_body"),
		EditedAt:     db.IntP(r, "edited_at"),
		RevokedAt:    db.IntP(r, "revoked_at"),
		SentAt:       db.Int(r, "sent_at"),
		Reactions:    []Reaction{},
	}
	if m.SenderName == nil {
		m.SenderName = strP(r, "sender_name")
	}
	if r["md_id"] != nil {
		m.Media = &MediaItem{
			ID:        db.Int(r, "md_id"),
			Kind:      str(r["md_kind"]),
			Mime:      strP(r, "md_mime"),
			Bytes:     db.IntP(r, "md_bytes"),
			Filename:  strP(r, "md_filename"),
			Seconds:   db.IntP(r, "md_seconds"),
			Width:     db.IntP(r, "md_width"),
			Height:    db.IntP(r, "md_height"),
			VoiceNote: one(r, "md_voice_note"),
			Status:    str(r["md_status"]),
			ObjectKey: strP(r, "md_object_key"),
		}
	}
	return m
}

// PageOptions picks a page of a thread. Before and Around are message ids;
// nil means unset.
type PageOptions struct {
	Before, Around *int64
	Limit          int
}

// Page is one page of a thread, oldest first.
type Page struct {
	Messages []MessageItem `json:"messages"`
	HasOlder bool          `json:"hasOlder"`
	HasNewer bool          `json:"hasNewer"`
}

func marks(n int) string { return strings.TrimSuffix(strings.Repeat("?,", n), ",") }

// ChatMessages is one page of a thread, oldest first, ending just before
// Before, centred on Around (a search hit deep in a long thread), or at the
// newest message. Reactions ride on their targets instead of being rows.
func ChatMessages(ctx context.Context, q db.Sql, chatID int64, o PageOptions) (Page, error) {
	limit := min(max(o.Limit, 1), 200)
	before := o.Before
	if o.Around != nil && *o.Around != 0 {
		target, err := q.Get(ctx, "SELECT sent_at, id FROM messages WHERE id = ? AND chat_id = ?", *o.Around, chatID)
		if err != nil {
			return Page{}, err
		}
		if target != nil {
			// The message half a page newer than the hit; the page ends just before it.
			anchor, err := q.Get(ctx, `SELECT id FROM messages WHERE chat_id = ? AND type != 'reaction'
           AND (sent_at > ? OR (sent_at = ? AND id > ?))
         ORDER BY sent_at, id LIMIT 1 OFFSET ?`, chatID, db.Int(target, "sent_at"), db.Int(target, "sent_at"), db.Int(target, "id"), limit/2)
			if err != nil {
				return Page{}, err
			}
			before = nil
			if anchor != nil {
				id := db.Int(anchor, "id")
				before = &id
			}
		}
	}
	var cursor db.Row
	if before != nil && *before != 0 {
		var err error
		if cursor, err = q.Get(ctx, "SELECT sent_at, id FROM messages WHERE id = ? AND chat_id = ?", *before, chatID); err != nil {
			return Page{}, err
		}
	}
	args := []any{chatID}
	where := ""
	if cursor != nil {
		where = "AND (m.sent_at < ? OR (m.sent_at = ? AND m.id < ?))"
		args = append(args, db.Int(cursor, "sent_at"), db.Int(cursor, "sent_at"), db.Int(cursor, "id"))
	}
	args = append(args, limit+1)
	rows, err := q.All(ctx, `SELECT m.*, sc.saved_name AS sender_saved_name,
       md.id AS md_id, md.kind AS md_kind, md.mime AS md_mime, md.bytes AS md_bytes, md.filename AS md_filename,
       md.seconds AS md_seconds, md.width AS md_width, md.height AS md_height, md.voice_note AS md_voice_note,
       md.status AS md_status, md.object_key AS md_object_key
     FROM messages m
     LEFT JOIN contacts sc ON sc.account_id = m.account_id AND sc.jid = m.sender_jid
     LEFT JOIN media md ON md.message_id = m.id
     WHERE m.chat_id = ? AND m.type != 'reaction' `+where+`
     ORDER BY m.sent_at DESC, m.id DESC LIMIT ?`, args...)
	if err != nil {
		return Page{}, err
	}
	hasOlder := len(rows) > limit
	// The cursor message itself is newer than the page, so a cursor means more below.
	hasNewer := cursor != nil
	pageRows := rows[:min(len(rows), limit)]
	page := make([]MessageItem, len(pageRows))
	for i, r := range pageRows {
		page[len(pageRows)-1-i] = messageItem(r)
	}
	if len(page) == 0 {
		return Page{Messages: page, HasOlder: hasOlder, HasNewer: hasNewer}, nil
	}

	ids := make([]any, 0, len(page)+1)
	ids = append(ids, chatID)
	for _, m := range page {
		ids = append(ids, m.WaMessageID)
	}
	reactions, err := q.All(ctx, `SELECT reaction_to, reaction_emoji, direction, sender_jid, sender_name, sent_at FROM messages
     WHERE chat_id = ? AND type = 'reaction' AND reaction_to IN (`+marks(len(page))+`) ORDER BY sent_at`, ids...)
	if err != nil {
		return Page{}, err
	}
	// Each sender's latest reaction to a message wins; an empty one removes
	// theirs. Order follows a JS Map: first seen, kept on update.
	type senders struct {
		order []string
		rows  map[string]db.Row
	}
	var targets []string
	latest := map[string]*senders{}
	for _, r := range reactions {
		target := str(r["reaction_to"])
		who := "them"
		if str(r["direction"]) == "out" {
			who = "me"
		} else if r["sender_jid"] != nil {
			who = str(r["sender_jid"])
		}
		s := latest[target]
		if s == nil {
			s = &senders{rows: map[string]db.Row{}}
			latest[target] = s
			targets = append(targets, target)
		}
		if _, ok := s.rows[who]; !ok {
			s.order = append(s.order, who)
		}
		s.rows[who] = r
	}
	byWa := map[string]int{}
	for i, m := range page {
		byWa[m.WaMessageID] = i
	}
	for _, target := range targets {
		i, ok := byWa[target]
		if !ok {
			continue
		}
		s := latest[target]
		for _, who := range s.order {
			r := s.rows[who]
			if e := r["reaction_emoji"]; e == nil || str(e) == "" {
				continue
			}
			page[i].Reactions = append(page[i].Reactions, Reaction{Emoji: str(r["reaction_emoji"]), FromMe: str(r["direction"]) == "out", SenderName: strP(r, "sender_name")})
		}
	}

	var quoteRows []db.Row
	for _, r := range rows {
		if r["quoted_wa_message_id"] != nil {
			quoteRows = append(quoteRows, r)
		}
	}
	if len(quoteRows) > 0 {
		var qids []string
		seen := map[string]bool{}
		for _, r := range quoteRows {
			id := str(r["quoted_wa_message_id"])
			if !seen[id] {
				seen[id] = true
				qids = append(qids, id)
			}
		}
		args := []any{chatID}
		for _, id := range qids {
			args = append(args, id)
		}
		found, err := q.All(ctx, "SELECT m.id, m.wa_message_id, m.body, m.type, m.direction, md.filename FROM messages m LEFT JOIN media md ON md.message_id = m.id WHERE m.chat_id = ? AND m.wa_message_id IN ("+marks(len(qids))+")", args...)
		if err != nil {
			return Page{}, err
		}
		qmap := map[string]db.Row{}
		for _, f := range found {
			qmap[str(f["wa_message_id"])] = f
		}
		for _, r := range quoteRows {
			id := db.Int(r, "id")
			for i := range page {
				if page[i].ID != id {
					continue
				}
				qid := str(r["quoted_wa_message_id"])
				quoted := &Quoted{WaMessageID: qid}
				if f, ok := qmap[qid]; ok {
					rowID := db.Int(f, "id")
					quoted.ID = &rowID
					quoted.Body, quoted.Type, quoted.Direction = strP(f, "body"), strP(f, "type"), strP(f, "direction")
					quoted.Filename = strP(f, "filename")
				}
				page[i].Quoted = quoted
				break
			}
		}
	}
	return Page{Messages: page, HasOlder: hasOlder, HasNewer: hasNewer}, nil
}

// Event is a triage event on a chat: a note or a state change.
type Event struct {
	ID        int64   `json:"id"`
	Kind      string  `json:"kind"`
	Body      *string `json:"body"`
	Actor     string  `json:"actor"`
	CreatedAt int64   `json:"createdAt"`
}

func ChatEvents(ctx context.Context, q db.Sql, chatID int64) ([]Event, error) {
	rows, err := q.All(ctx, "SELECT id, kind, body, actor, created_at FROM chat_events WHERE chat_id = ? ORDER BY created_at, id", chatID)
	if err != nil {
		return nil, err
	}
	out := make([]Event, 0, len(rows))
	for _, r := range rows {
		out = append(out, Event{ID: db.Int(r, "id"), Kind: str(r["kind"]), Body: strP(r, "body"), Actor: str(r["actor"]), CreatedAt: db.Int(r, "created_at")})
	}
	return out, nil
}

// JavaScript's \s, \p{Z} for the spaces it shares with Unicode, and \p{P}.
var wordSplit = regexp.MustCompile(`[\t\n\v\f\r\x{FEFF}\p{Z}\p{P}]+`)

// FtsQuery turns what a person typed into a safe FTS5 query: every word
// quoted, the last one as a prefix, so "rumah banjar" finds "rumah di
// Banjarbaru". false when there is no word.
func FtsQuery(s string) (string, bool) {
	var words []string
	for _, w := range wordSplit.Split(norm.NFKC.String(s), -1) {
		if w = TrimJS(w); w != "" {
			words = append(words, w)
		}
	}
	if len(words) > 8 {
		words = words[:8]
	}
	if len(words) == 0 {
		return "", false
	}
	out := make([]string, len(words))
	for i, w := range words {
		out[i] = `"` + strings.ReplaceAll(w, `"`, `""`) + `"`
		if i == len(words)-1 {
			out[i] += "*"
		}
	}
	return strings.Join(out, " "), true
}

// Hit is one message search found.
type Hit struct {
	ID         int64     `json:"id"`
	ChatID     int64     `json:"chatId"`
	Chat       *ChatItem `json:"chat"`
	Direction  string    `json:"direction"`
	Type       string    `json:"type"`
	SentAt     int64     `json:"sentAt"`
	SenderName *string   `json:"senderName"`
	Revoked    bool      `json:"revoked"`
	Snippet    string    `json:"snippet"`
}

// SearchResult is chats whose name or number matches, and message hits.
type SearchResult struct {
	Chats    []ChatItem `json:"chats"`
	Messages []Hit      `json:"messages"`
}

var (
	nonDigit = regexp.MustCompile(`[^0-9]`)
	likeMeta = regexp.MustCompile(`[%_]`)
)

// Search finds chats and messages; limit is 50 in the API.
func Search(ctx context.Context, q db.Sql, account, text string, limit int) (SearchResult, error) {
	res := SearchResult{Chats: []ChatItem{}, Messages: []Hit{}}
	fts, ok := FtsQuery(text)
	// People type "0812-..." while numbers are stored as "62812...".
	typed := nonDigit.ReplaceAllString(text, "")
	digits := typed
	if strings.HasPrefix(typed, "0") {
		digits = "62" + typed[1:]
	}
	trimmed := TrimJS(text)
	like := "%" + likeMeta.ReplaceAllString(trimmed, "") + "%"
	if jsstr.Len(trimmed) >= 2 {
		match := ""
		if len(digits) >= 4 {
			match = digits
		}
		rows, err := q.All(ctx, chatSelect+` WHERE c.account_id = ? AND (
               (? != '' AND (c.wa_id LIKE ? OR c.lid LIKE ?)) OR c.title LIKE ? OR EXISTS (
                 SELECT 1 FROM contacts ct WHERE ct.account_id = c.account_id
                   AND ((c.wa_id IS NOT NULL AND ct.wa_id = c.wa_id) OR (c.lid IS NOT NULL AND ct.lid = c.lid))
                   AND (ct.saved_name LIKE ? OR ct.profile_name LIKE ?)))
             ORDER BY c.last_message_at DESC LIMIT 10`, account, match, "%"+digits+"%", "%"+digits+"%", like, like, like)
		if err != nil {
			return res, err
		}
		res.Chats = chatItems(rows)
	}
	if !ok {
		return res, nil
	}
	rows, err := q.All(ctx, `SELECT m.id, m.chat_id, m.direction, m.type, m.sent_at, m.sender_name, m.revoked_at,
       snippet(messages_fts, 0, ?, ?, '…', 14) AS snippet
     FROM messages_fts f JOIN messages m ON m.id = f.rowid
     WHERE messages_fts MATCH ? AND m.account_id = ?
     ORDER BY m.sent_at DESC LIMIT ?`, MarkStart, MarkEnd, fts, account, min(limit, 100))
	if err != nil {
		return res, err
	}
	chats := map[int64]*ChatItem{}
	for _, r := range rows {
		id := db.Int(r, "chat_id")
		if _, done := chats[id]; done {
			continue
		}
		c, err := GetChat(ctx, q, account, id)
		if err != nil {
			return res, err
		}
		chats[id] = c
	}
	for _, r := range rows {
		snippet := ""
		if r["snippet"] != nil {
			snippet = str(r["snippet"])
		}
		res.Messages = append(res.Messages, Hit{
			ID:         db.Int(r, "id"),
			ChatID:     db.Int(r, "chat_id"),
			Chat:       chats[db.Int(r, "chat_id")],
			Direction:  str(r["direction"]),
			Type:       str(r["type"]),
			SentAt:     db.Int(r, "sent_at"),
			SenderName: strP(r, "sender_name"),
			Revoked:    r["revoked_at"] != nil,
			Snippet:    snippet,
		})
	}
	return res, nil
}

// Health is an account's socket state and freshness.
type Health struct {
	OK          bool    `json:"ok"`
	Socket      string  `json:"socket"`
	SocketAt    *int64  `json:"socketAt"`
	Detail      *string `json:"detail"`
	HeartbeatAt *int64  `json:"heartbeatAt"`
	LastEventAt *int64  `json:"lastEventAt"`
	Stale       bool    `json:"stale"`
	Now         int64   `json:"now"`
}

func HealthOf(ctx context.Context, q db.Sql, account string, now int64) (Health, error) {
	h, err := q.Get(ctx, "SELECT socket, socket_at, heartbeat_at, detail FROM health WHERE account_id = ?", account)
	if err != nil {
		return Health{}, err
	}
	last, err := q.Get(ctx, "SELECT max(received_at) AS t FROM raw_events")
	if err != nil {
		return Health{}, err
	}
	pulse := max(db.Int(h, "heartbeat_at"), db.Int(h, "socket_at"))
	stale := pulse == 0 || now-pulse > StaleMs
	socket := "unknown"
	if s := strP(h, "socket"); s != nil {
		socket = *s
	}
	return Health{
		OK:          socket == "open" && !stale,
		Socket:      socket,
		SocketAt:    db.IntP(h, "socket_at"),
		Detail:      strP(h, "detail"),
		HeartbeatAt: db.IntP(h, "heartbeat_at"),
		LastEventAt: db.IntP(last, "t"),
		Stale:       stale,
		Now:         now,
	}, nil
}

// StatusAccount is the accounts row, for /status.
type StatusAccount struct {
	Label           string  `json:"label"`
	MeWaID          *string `json:"meWaId"`
	Status          string  `json:"status"`
	StatusReason    *string `json:"statusReason"`
	StatusAt        *int64  `json:"statusAt"`
	HistorySync     string  `json:"historySync"`
	HistorySyncAt   *int64  `json:"historySyncAt"`
	HistoryMessages int64   `json:"historyMessages"`
}

type StatusTotals struct {
	Chats           int64 `json:"chats"`
	Groups          int64 `json:"groups"`
	Messages        int64 `json:"messages"`
	Contacts        int64 `json:"contacts"`
	RawEvents       int64 `json:"rawEvents"`
	RawErrors       int64 `json:"rawErrors"`
	PendingPatches  int64 `json:"pendingPatches"`
	BackfillPending int64 `json:"backfillPending"`
	// Profile photos: stored, known to be hidden or unset, never asked yet.
	AvatarsStored  int64 `json:"avatarsStored"`
	AvatarsNone    int64 `json:"avatarsNone"`
	AvatarsPending int64 `json:"avatarsPending"`
	DBBytes        int64 `json:"dbBytes"`
}

type StatusMedia struct {
	// Waiting for the phone to re-upload is still waiting.
	Pending     int64 `json:"pending"`
	Stored      int64 `json:"stored"`
	Placeholder int64 `json:"placeholder"`
	Failed      int64 `json:"failed"`
	// Kept for on-demand download (ADR 0005), fetched when first opened.
	Deferred int64 `json:"deferred"`
}

// Status is the archive's state, for /status.
type Status struct {
	Health  Health        `json:"health"`
	Account StatusAccount `json:"account"`
	Totals  StatusTotals  `json:"totals"`
	Media   StatusMedia   `json:"media"`
}

func StatusOf(ctx context.Context, q db.Sql, account string, now int64) (Status, error) {
	var st Status
	acct, err := q.Get(ctx, "SELECT * FROM accounts WHERE id = ?", account)
	if err != nil {
		return st, err
	}
	if acct == nil {
		return st, fmt.Errorf("no account row for %s", account)
	}
	mediaRows, err := q.All(ctx, "SELECT status, count(*) AS n FROM media GROUP BY status")
	if err != nil {
		return st, err
	}
	media := map[string]int64{}
	for _, r := range mediaRows {
		media[str(r["status"])] = db.Int(r, "n")
	}
	var firstErr error
	count := func(sql string) int64 {
		if firstErr != nil {
			return 0
		}
		r, err := q.Get(ctx, sql)
		if err != nil {
			firstErr = err
			return 0
		}
		return db.Int(r, "n")
	}
	size := count("SELECT page_count * page_size AS n FROM pragma_page_count(), pragma_page_size()")
	if st.Health, err = HealthOf(ctx, q, account, now); err != nil {
		return st, err
	}
	st.Account = StatusAccount{
		Label:           str(acct["label"]),
		MeWaID:          strP(acct, "me_wa_id"),
		Status:          str(acct["status"]),
		StatusReason:    strP(acct, "status_reason"),
		StatusAt:        db.IntP(acct, "status_at"),
		HistorySync:     str(acct["history_sync"]),
		HistorySyncAt:   db.IntP(acct, "history_sync_at"),
		HistoryMessages: db.Int(acct, "history_messages"),
	}
	st.Totals = StatusTotals{
		Chats:           count("SELECT count(*) AS n FROM chats"),
		Groups:          count("SELECT count(*) AS n FROM chats WHERE kind = 'group'"),
		Messages:        count("SELECT count(*) AS n FROM messages"),
		Contacts:        count("SELECT count(*) AS n FROM contacts"),
		RawEvents:       count("SELECT count(*) AS n FROM raw_events"),
		RawErrors:       count("SELECT count(*) AS n FROM raw_events WHERE processed_at IS NULL AND error IS NOT NULL"),
		PendingPatches:  count("SELECT count(*) AS n FROM pending_patches"),
		BackfillPending: count("SELECT count(*) AS n FROM chats WHERE backfill = 'pending'"),
		AvatarsStored:   count("SELECT count(*) AS n FROM chats WHERE avatar_key IS NOT NULL"),
		AvatarsNone:     count("SELECT count(*) AS n FROM chats WHERE avatar_key IS NULL AND avatar_at IS NOT NULL"),
		AvatarsPending:  count("SELECT count(*) AS n FROM chats WHERE avatar_at IS NULL AND last_message_at IS NOT NULL"),
		DBBytes:         size,
	}
	st.Media = StatusMedia{
		Pending:     media["pending"] + media["expired"],
		Stored:      media["stored"],
		Placeholder: media["placeholder"],
		Failed:      media["failed"],
		Deferred:    media["deferred"],
	}
	return st, firstErr
}

// Ref is a client's own reference on a chat (ADR 0006).
type Ref struct {
	ID        int64   `json:"id"`
	System    string  `json:"system"`
	Ref       string  `json:"ref"`
	URL       *string `json:"url"`
	Actor     string  `json:"actor"`
	CreatedAt int64   `json:"createdAt"`
}

func ExternalRefs(ctx context.Context, q db.Sql, chatID int64) ([]Ref, error) {
	rows, err := q.All(ctx, "SELECT id, system, ref, url, actor, created_at FROM external_refs WHERE chat_id = ? ORDER BY created_at, id", chatID)
	if err != nil {
		return nil, err
	}
	out := make([]Ref, 0, len(rows))
	for _, r := range rows {
		out = append(out, Ref{ID: db.Int(r, "id"), System: str(r["system"]), Ref: str(r["ref"]), URL: strP(r, "url"), Actor: str(r["actor"]), CreatedAt: db.Int(r, "created_at")})
	}
	return out, nil
}

// RequestMedia queues a deferred file (ADR 0005, policy on-demand) at the
// front of the ingest process's media queue, and returns the status it has
// after asking. found is false when the media row doesn't exist. Ported from
// src/shared/media.ts.
func RequestMedia(ctx context.Context, q db.Sql, mediaID int64) (status string, found bool, err error) {
	if _, err = q.Run(ctx, "UPDATE media SET status = 'pending', priority = 0, next_attempt_at = 0 WHERE id = ? AND status = 'deferred'", mediaID); err != nil {
		return "", false, err
	}
	r, err := q.Get(ctx, "SELECT status FROM media WHERE id = ?", mediaID)
	if err != nil || r == nil {
		return "", false, err
	}
	return str(r["status"]), true, nil
}
