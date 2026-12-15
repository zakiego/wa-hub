// Package stats computes per local day messages in and out, new chats, and
// first-response time counted in business hours. Day, zone and hours come
// from the account's policy (ADR 0005). Computed from the messages table on
// request. Ported from src/api/stats.ts; the SQL is unchanged.
//
// A chat counts as new on the day of its first message. That's known when
// the first message stored arrived live, or once the backfill is done with
// the chat. A chat known only from history whose backfill isn't done may have
// older messages, so it's left out of "new" and counted in historyPending.
// The one per-message read pages through, since Lumbung caps the rows a
// single statement returns.
package stats

import (
	"context"
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/zakiego/wa-hub/internal/db"
	"github.com/zakiego/wa-hub/internal/tz"
)

const (
	dayMs    = 86_400_000
	pageRows = 5_000
)

func floorDiv(a, b int64) int64 {
	q := a / b
	if (a%b != 0) && ((a < 0) != (b < 0)) {
		q--
	}
	return q
}

// LocalDay is YYYY-MM-DD of moment t at a zone offset.
func LocalDay(t, offset int64) string {
	return time.UnixMilli(t + offset).UTC().Format("2006-01-02")
}

// BusinessMs is the milliseconds between two moments that fall inside
// business hours open to close, in the zone at offset.
func BusinessMs(start, end int64, open, close int, offset int64) int64 {
	if end <= start {
		return 0
	}
	var total int64
	// Walk local days; a reply weeks later is still a handful of iterations.
	for dayStart := floorDiv(start+offset, dayMs)*dayMs - offset; dayStart < end; dayStart += dayMs {
		o := dayStart + int64(open)*3_600_000
		c := dayStart + int64(close)*3_600_000
		total += max(0, min(end, c)-max(start, o))
	}
	return total
}

// Median of xs, nil for none. An even count rounds half up, as Math.round.
func Median(xs []int64) *int64 {
	if len(xs) == 0 {
		return nil
	}
	s := append([]int64(nil), xs...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	mid := len(s) / 2
	var m int64
	if len(s)%2 == 1 {
		m = s[mid]
	} else {
		m = floorDiv(s[mid-1]+s[mid]+1, 2)
	}
	return &m
}

// Msg is one message as the gaps need it.
type Msg struct {
	ID        int64
	ChatID    int64
	Direction string
	Type      string
	RevokedAt *int64
	SentAt    int64
}

// Gap is one first-response wait.
type Gap struct{ Start, End int64 }

// ResponseGaps is, for each burst of customer messages, the time from its
// first message to the next reply. Bursts that never got a reply are left
// out. msgs are in (chat, sent_at, id) order.
func ResponseGaps(msgs []Msg) []Gap {
	gaps := []Gap{}
	chat := int64(-1)
	var waiting *int64
	for _, m := range msgs {
		if m.ChatID != chat {
			chat = m.ChatID
			waiting = nil
		}
		if m.Direction == "in" {
			if m.Type == "reaction" || m.Type == "system" || m.RevokedAt != nil {
				continue
			}
			if waiting == nil {
				at := m.SentAt
				waiting = &at
			}
		} else if m.Type != "system" && waiting != nil {
			gaps = append(gaps, Gap{Start: *waiting, End: m.SentAt})
			waiting = nil
		}
	}
	return gaps
}

// Options picks the range and the account's zone and hours.
type Options struct {
	// Days is clamped to 1..180 after a floor.
	Days     float64
	Now      int64
	Timezone string
	Open     int
	Close    int
}

type Hours struct {
	Open  int    `json:"open"`
	Close int    `json:"close"`
	Tz    string `json:"tz"`
}

type Totals struct {
	In               int64  `json:"in"`
	Out              int64  `json:"out"`
	NewChats         int64  `json:"newChats"`
	MedianResponseMs *int64 `json:"medianResponseMs"`
	Responses        int    `json:"responses"`
	WaitingOver2h    int64  `json:"waitingOver2h"`
}

type Day struct {
	Day              string `json:"day"`
	In               int64  `json:"in"`
	Out              int64  `json:"out"`
	NewChats         int64  `json:"newChats"`
	MedianResponseMs *int64 `json:"medianResponseMs"`
	Responses        int    `json:"responses"`
}

type Result struct {
	Days           int    `json:"days"`
	From           int64  `json:"from"`
	BusinessHours  Hours  `json:"businessHours"`
	Totals         Totals `json:"totals"`
	HistoryPending int64  `json:"historyPending"`
	Series         []Day  `json:"series"`
}

// Stats computes the stats for one account.
func Stats(ctx context.Context, q db.Sql, account string, o Options) (Result, error) {
	// The offset in force now, used for the whole range: exact for zones
	// without daylight saving (every Indonesian one).
	off, err := tz.OffsetMs(o.Timezone, o.Now)
	if err != nil {
		return Result{}, err
	}
	days := 180
	if d := o.Days; d < 181 {
		days = int(max(math.Floor(d), 1))
	}
	todayStart := floorDiv(o.Now+off, dayMs)*dayMs - off
	from := todayStart - int64(days-1)*dayMs

	type day struct {
		Day
		responses []int64
	}
	var order []string
	perDay := map[string]*day{}
	for t := from; t <= todayStart; t += dayMs {
		d := LocalDay(t, off)
		if _, ok := perDay[d]; !ok {
			order = append(order, d)
		}
		perDay[d] = &day{Day: Day{Day: d}}
	}

	counts, err := q.All(ctx, fmt.Sprintf(`SELECT date((m.sent_at + %d) / 1000, 'unixepoch') AS day, m.direction, count(*) AS n
     FROM messages m JOIN chats c ON c.id = m.chat_id
     WHERE m.account_id = ? AND c.kind = 'dm' AND m.sent_at >= ? AND m.type NOT IN ('reaction', 'system')
     GROUP BY day, m.direction`, off), account, from)
	if err != nil {
		return Result{}, err
	}
	for _, r := range counts {
		d := perDay[db.Str(r, "day")]
		if d == nil {
			continue
		}
		if db.Str(r, "direction") == "in" {
			d.In = db.Int(r, "n")
		} else {
			d.Out = db.Int(r, "n")
		}
	}

	// SQLite takes the bare origin from the row min() picked, the first
	// message's, only while min() is the query's one aggregate.
	firsts, err := q.All(ctx, fmt.Sprintf(`SELECT date((first + %d) / 1000, 'unixepoch') AS day, count(*) AS n FROM (
       SELECT min(m.sent_at) AS first, m.origin AS origin, c.backfill AS backfill
       FROM messages m JOIN chats c ON c.id = m.chat_id
       WHERE m.account_id = ? AND c.kind = 'dm' GROUP BY m.chat_id
     ) WHERE first >= ? AND (backfill = 'done' OR origin != 'history') GROUP BY day`, off), account, from)
	if err != nil {
		return Result{}, err
	}
	for _, r := range firsts {
		if d := perDay[db.Str(r, "day")]; d != nil {
			d.NewChats = db.Int(r, "n")
		}
	}

	// A week of lead-in so a burst that started before the window still pairs
	// up. Keyset pages on (chat_id, sent_at, id), the order ResponseGaps needs.
	var msgs []Msg
	var after *Msg
	for {
		sql := `SELECT m.id, m.chat_id, m.direction, m.type, m.revoked_at, m.sent_at FROM messages m JOIN chats c ON c.id = m.chat_id
       WHERE m.account_id = ? AND c.kind = 'dm' AND m.sent_at >= ?
         `
		args := []any{account, from - 7*dayMs}
		if after != nil {
			sql += "AND (m.chat_id, m.sent_at, m.id) > (?, ?, ?)"
			args = append(args, after.ChatID, after.SentAt, after.ID)
		}
		sql += `
       ORDER BY m.chat_id, m.sent_at, m.id LIMIT ?`
		args = append(args, pageRows)
		page, err := q.All(ctx, sql, args...)
		if err != nil {
			return Result{}, err
		}
		for _, r := range page {
			msgs = append(msgs, Msg{
				ID: db.Int(r, "id"), ChatID: db.Int(r, "chat_id"), Direction: db.Str(r, "direction"),
				Type: db.Str(r, "type"), RevokedAt: db.IntP(r, "revoked_at"), SentAt: db.Int(r, "sent_at"),
			})
		}
		if len(page) < pageRows {
			break
		}
		last := msgs[len(msgs)-1]
		after = &last
	}
	all := []int64{}
	for _, g := range ResponseGaps(msgs) {
		if g.Start < from {
			continue
		}
		ms := BusinessMs(g.Start, g.End, o.Open, o.Close, off)
		all = append(all, ms)
		if d := perDay[LocalDay(g.Start, off)]; d != nil {
			d.responses = append(d.responses, ms)
		}
	}

	waiting, err := q.Get(ctx, `SELECT count(*) AS n FROM chats WHERE account_id = ? AND kind = 'dm' AND needs_reply = 1
       AND (state = 'open' OR (state = 'snoozed' AND coalesce(snoozed_until, 0) <= ?)) AND awaiting_since < ?`, account, o.Now, o.Now-2*3_600_000)
	if err != nil {
		return Result{}, err
	}
	pending, err := q.Get(ctx, `SELECT count(*) AS n FROM (
       SELECT min(m.sent_at) AS first, m.origin AS origin, c.last_message_at AS last
       FROM messages m JOIN chats c ON c.id = m.chat_id
       WHERE m.account_id = ? AND c.kind = 'dm' AND c.backfill != 'done' GROUP BY m.chat_id
     ) WHERE last >= ? AND origin = 'history'`, account, from)
	if err != nil {
		return Result{}, err
	}

	res := Result{
		Days:           days,
		From:           from,
		BusinessHours:  Hours{Open: o.Open, Close: o.Close, Tz: o.Timezone},
		HistoryPending: db.Int(pending, "n"),
		Series:         make([]Day, 0, len(order)),
	}
	for _, k := range order {
		d := perDay[k]
		d.MedianResponseMs = Median(d.responses)
		d.Responses = len(d.responses)
		res.Series = append(res.Series, d.Day)
		res.Totals.In += d.In
		res.Totals.Out += d.Out
		res.Totals.NewChats += d.NewChats
	}
	res.Totals.MedianResponseMs = Median(all)
	res.Totals.Responses = len(all)
	res.Totals.WaitingOver2h = db.Int(waiting, "n")
	return res, nil
}
