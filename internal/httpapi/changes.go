package httpapi

// GET /api/v1/changes?cursor=&limit=&since=
//
// The changes feed Recall pulls: every message in the accounts the token can
// read, oldest insert first, so a reader that keeps the cursor sees each
// message once. Items use Recall's generic feed kind "event", so Recall needs
// no wa-hub code: { kind: "event", id: "<account>:<wa_message_id>", updatedAt,
// url, deleted, data: { group, title, note, at, from, text } }. Recall turns
// each chat's day into one note once the day is over.
//
// A message is in the feed when it was inserted, so an edit or a delete for
// everyone made after that is not sent again. The cursor keeps a floor on
// sent_at, picked when the feed starts (since, default 30 days back), so a
// history sync that pulls in old messages later doesn't send them.

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/zakiego/wa-hub/internal/accounts"
	"github.com/zakiego/wa-hub/internal/mcpserver"
	"github.com/zakiego/wa-hub/internal/queries"
)

const (
	changesDefaultLimit = 100
	changesMaxLimit     = 200
	// changesBackfill is how far back a new feed starts when since is unset.
	changesBackfill = 30 * 24 * time.Hour
)

// changesCursor is the feed position: the sent_at floor and, per account,
// the last message id sent.
type changesCursor struct {
	V     int              `json:"v"`
	Since int64            `json:"since"`
	Pos   map[string]int64 `json:"pos"`
}

func encodeCursor(c changesCursor) string {
	b, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(b)
}

func decodeCursor(s string) (changesCursor, bool) {
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return changesCursor{}, false
	}
	var c changesCursor
	if json.Unmarshal(b, &c) != nil || c.V != 1 || c.Since < 0 {
		return changesCursor{}, false
	}
	if c.Pos == nil {
		c.Pos = map[string]int64{}
	}
	return c, true
}

// parseSince takes epoch milliseconds, an RFC 3339 time or a YYYY-MM-DD date (UTC).
func parseSince(s string) (int64, bool) {
	if n, err := strconv.ParseInt(s, 10, 64); err == nil && n >= 0 {
		return n, true
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t.UnixMilli(), true
	}
	if t, err := time.Parse("2006-01-02", s); err == nil {
		return t.UnixMilli(), true
	}
	return 0, false
}

func isoMs(ms int64) string { return time.UnixMilli(ms).UTC().Format("2006-01-02T15:04:05.000Z") }

type changeItem struct {
	Kind      string     `json:"kind"`
	ID        string     `json:"id"`
	UpdatedAt string     `json:"updatedAt"`
	URL       string     `json:"url"`
	Deleted   bool       `json:"deleted"`
	Data      changeData `json:"data"`
}

// changeData is a Recall event: one line in a chat's day.
type changeData struct {
	// Group is the chat, "<account>:<chat jid>".
	Group string `json:"group"`
	// Title names the chat: "WhatsApp with Rina" or "WhatsApp group Family".
	Title string `json:"title"`
	// Note says which account and chat it is, and who "me" is.
	Note string `json:"note"`
	At   string `json:"at"`
	// From is "me" for the account itself, else the sender's best name.
	From string `json:"from"`
	// Text is the message, with a media label in front: "[image] Foto".
	Text string `json:"text"`
}

// chatTitle and chatNote describe a chat for Recall's day note.
func chatTitle(kind, name string) string {
	if kind == "group" {
		return "WhatsApp group " + name
	}
	return "WhatsApp with " + name
}

func chatNote(acct accounts.Account, kind, name string) string {
	account := acct.ID
	if acct.Label != "" && acct.Label != acct.ID {
		account = acct.Label + " (" + acct.ID + ")"
	}
	where := "a chat with " + name
	if kind == "group" {
		where = `the group "` + name + `"`
	}
	return "WhatsApp messages on the " + account + " account, in " + where + `. Lines from "me" were sent from this account.`
}

// lineText is the message with its media label; "" when there's nothing to
// say, like a sticker without a caption.
func lineText(m queries.ChangeRow) string {
	body := ""
	if m.Body != nil {
		body = strings.TrimSpace(*m.Body)
	}
	media := mediaOf(m)
	if media == nil {
		return body
	}
	if body == "" && m.MediaKind != nil && *m.MediaKind == "sticker" {
		return ""
	}
	return strings.TrimSpace("[" + *media + "] " + body)
}

// senderOf is who sent an inbound message, best name first; nil for "me".
func senderOf(m queries.ChangeRow, chatName string) *string {
	if m.Direction == "out" {
		return nil
	}
	who := "someone"
	switch {
	case m.SenderName != nil && *m.SenderName != "":
		who = *m.SenderName
	case m.Chat.Kind != nil && *m.Chat.Kind == "dm":
		who = chatName
	case m.SenderJid != nil && *m.SenderJid != "":
		who = *m.SenderJid
		if at := strings.IndexByte(who, '@'); at > 0 && strings.HasSuffix(who, "@s.whatsapp.net") {
			who = "+" + who[:at]
		}
	}
	return &who
}

// mediaOf is a short label like "image", "voice note" or `document "a.pdf"`.
func mediaOf(m queries.ChangeRow) *string {
	if m.MediaKind == nil {
		return nil
	}
	label := *m.MediaKind
	if m.VoiceNote {
		label = "voice note"
	}
	if m.Filename != nil && *m.Filename != "" {
		label += ` "` + *m.Filename + `"`
	}
	return &label
}

func (a *app) changes(w http.ResponseWriter, r *http.Request) error {
	if r.Method != http.MethodGet {
		return notFound(w)
	}
	p := stateOf(r).principal
	limitText, hasLimit := query(r, "limit")
	limit := clampInt(orDefault(limitText, hasLimit, changesDefaultLimit), 1, changesMaxLimit)
	var cur changesCursor
	if s, ok := query(r, "cursor"); ok && s != "" {
		var valid bool
		if cur, valid = decodeCursor(s); !valid {
			return fail(w, http.StatusBadRequest, "bad_cursor")
		}
	} else {
		cur = changesCursor{V: 1, Since: a.now() - changesBackfill.Milliseconds(), Pos: map[string]int64{}}
		if s, ok := query(r, "since"); ok && s != "" {
			n, valid := parseSince(s)
			if !valid {
				return fail(w, http.StatusBadRequest, "bad_since")
			}
			cur.Since = n
		}
	}

	// One sorted list per account, merged by insert time. Each account's
	// rows stay in id order, so its cursor is simply the last id taken.
	type lane struct {
		c    *AccountCtx
		rows []queries.ChangeRow
		upTo int64
		next int
	}
	var lanes []*lane
	for i := range a.o.Accounts {
		c := &a.o.Accounts[i]
		if !p.CanRead(c.Account.ID) {
			continue
		}
		upTo, err := queries.MaxMessageID(r.Context(), c.DB)
		if err != nil {
			return err
		}
		rows, err := queries.Changes(r.Context(), c.DB, cur.Pos[c.Account.ID], upTo, cur.Since, limit+1)
		if err != nil {
			return err
		}
		lanes = append(lanes, &lane{c: c, rows: rows, upTo: upTo})
	}

	items := []changeItem{}
	for len(items) < limit {
		var pick *lane
		for _, l := range lanes {
			if l.next >= len(l.rows) {
				continue
			}
			if pick == nil || l.rows[l.next].ReceivedAt < pick.rows[pick.next].ReceivedAt {
				pick = l
			}
		}
		if pick == nil {
			break
		}
		m := pick.rows[pick.next]
		pick.next++
		text := lineText(m)
		if text == "" {
			continue
		}
		acct := pick.c.Account
		name := mcpserver.ChatName(m.Chat)
		kind := ""
		if m.Chat.Kind != nil {
			kind = *m.Chat.Kind
		}
		from := "me"
		if who := senderOf(m, name); who != nil {
			from = *who
		}
		items = append(items, changeItem{
			Kind:      "event",
			ID:        acct.ID + ":" + m.WaMessageID,
			UpdatedAt: isoMs(m.ReceivedAt),
			Data: changeData{
				Group: acct.ID + ":" + m.Chat.Jid, Title: chatTitle(kind, name), Note: chatNote(acct, kind, name),
				At: isoMs(m.SentAt), From: from, Text: text,
			},
		})
	}

	hasMore := false
	next := changesCursor{V: 1, Since: cur.Since, Pos: map[string]int64{}}
	for k, v := range cur.Pos {
		next.Pos[k] = v
	}
	for _, l := range lanes {
		id := l.c.Account.ID
		switch {
		case l.next < len(l.rows):
			// Rows left over (at least the probe row when the account has more
			// than a page): the account resumes after the last one taken.
			hasMore = true
			if l.next > 0 {
				next.Pos[id] = l.rows[l.next-1].ID
			}
		default:
			// Read to the end: skip past the rows the filter dropped too.
			if l.upTo > next.Pos[id] {
				next.Pos[id] = l.upTo
			}
		}
	}
	return writeJSON(w, http.StatusOK, struct {
		Items      []changeItem `json:"items"`
		NextCursor string       `json:"nextCursor"`
		HasMore    bool         `json:"hasMore"`
	}{items, encodeCursor(next), hasMore})
}
