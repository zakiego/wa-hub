// Package outbox is how a text gets from the app to WhatsApp (ADR 0009). The
// app and an account's ingest never talk directly (ADR 0003), so, like a
// pair request, a send goes through the account's own database:
//
//  1. The app queues the text (Enqueue), for a caller that holds the send
//     scope on an account whose policy allows sending.
//  2. The account's ingest takes the oldest queued row (Take), sends it and
//     records the id WhatsApp gave (Sent), or why it failed (Fail).
//  3. The dashboard polls the chat's rows (ForChat) to show a text as
//     sending, sent or failed.
//
// A row is sent at most once. Take marks it sending before the socket is
// asked, and a row found sending on start (Recover) ends as failed, since
// nobody can tell whether it left. A row older than StaleMs is never sent:
// a reply written while the socket was down must not go out hours later.
package outbox

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/zakiego/wa-hub/internal/db"
)

const (
	// MaxBody is the longest text taken, in characters.
	MaxBody = 4096
	// StaleMs is how long a queued row may wait for the socket.
	StaleMs int64 = 2 * 60_000
	// PollMs is how often an ingest looks for a queued row.
	PollMs int64 = 1_000
	// PerMinute and PerHour cap what one account queues, whoever asks. A
	// person typing never gets near them; a client in a loop does.
	PerMinute = 20
	PerHour   = 200
	// RecentMs is how long a settled row stays in ForChat, so the dashboard
	// sees a send end.
	RecentMs int64 = 2 * 60_000
)

// Statuses. Queued and Sending are in flight; Sent and Failed are settled.
const (
	StatusQueued  = "queued"
	StatusSending = "sending"
	StatusSent    = "sent"
	StatusFailed  = "failed"
)

// Why a row failed without being handed to WhatsApp.
const (
	ReasonStale       = "not sent: WhatsApp was not connected within 2 minutes"
	ReasonInterrupted = "may not have been sent: the connection stopped mid-send. Check the chat before sending it again"
	// ReasonUnconfirmed is a text WhatsApp may have taken without saying so
	// in time. Sending it again could deliver it twice.
	ReasonUnconfirmed = "may have been sent: WhatsApp didn't confirm it in time. Check the chat before sending it again"
	// SendingMs is how long a row may stay sending before anyone may call it
	// interrupted: the ingest's 30 s send timeout, and room to record it.
	SendingMs int64 = 90_000
)

// Uncertain says whether a failed row may still have reached the person, so
// it must not be offered for a one-tap resend.
func Uncertain(why string) bool {
	return strings.HasPrefix(why, "may ")
}

var (
	// ErrEmpty is a text with nothing in it.
	ErrEmpty = errors.New("the text is empty")
	// ErrTooLong is a text over MaxBody.
	ErrTooLong = errors.New("the text is too long")
	// ErrRate is an account past PerMinute or PerHour.
	ErrRate = errors.New("too many messages queued; wait a minute")
)

// Item is one outbox row.
type Item struct {
	// Uncertain marks a failed row that may have reached the person anyway.
	ID          int64   `json:"id"`
	ChatID      int64   `json:"chatId"`
	Body        string  `json:"body"`
	Status      string  `json:"status"`
	WaMessageID *string `json:"waMessageId"`
	Error       *string `json:"error"`
	Uncertain   bool    `json:"uncertain"`
	Actor       string  `json:"actor"`
	CreatedAt   int64   `json:"createdAt"`
	UpdatedAt   int64   `json:"updatedAt"`
}

func item(r db.Row) Item {
	it := Item{
		ID:          db.Int(r, "id"),
		ChatID:      db.Int(r, "chat_id"),
		Body:        db.Str(r, "body"),
		Status:      db.Str(r, "status"),
		WaMessageID: db.StrP(r, "wa_message_id"),
		Error:       db.StrP(r, "error"),
		Actor:       db.Str(r, "actor"),
		CreatedAt:   db.Int(r, "created_at"),
		UpdatedAt:   db.Int(r, "updated_at"),
	}
	it.Uncertain = it.Status == StatusFailed && it.Error != nil && Uncertain(*it.Error)
	return it
}

const cols = `id, chat_id, body, status, wa_message_id, error, actor, created_at, updated_at`

// Clean trims a text and checks its length.
func Clean(body string) (string, error) {
	body = strings.TrimSpace(strings.ReplaceAll(body, "\r\n", "\n"))
	if body == "" {
		return "", ErrEmpty
	}
	if utf8.RuneCountInString(body) > MaxBody {
		return "", ErrTooLong
	}
	return body, nil
}

// Enqueue queues body for chatID, which the caller has checked belongs to
// account. It refuses an account past its rate.
func Enqueue(ctx context.Context, d db.DB, account string, chatID int64, body, actor string, now int64) (*Item, error) {
	body, err := Clean(body)
	if err != nil {
		return nil, err
	}
	var out *Item
	err = d.Tx(ctx, func(q db.Sql) error {
		r, err := q.Get(ctx,
			`SELECT count(*) FILTER (WHERE created_at > ?) AS minute, count(*) AS hour
       FROM outbox WHERE account_id = ? AND created_at > ?`,
			now-60_000, account, now-3_600_000)
		if err != nil {
			return err
		}
		if db.Int(r, "minute") >= PerMinute || db.Int(r, "hour") >= PerHour {
			return ErrRate
		}
		row, err := q.Get(ctx,
			`INSERT INTO outbox (account_id, chat_id, body, status, actor, created_at, updated_at)
       VALUES (?, ?, ?, 'queued', ?, ?, ?) RETURNING `+cols,
			account, chatID, body, actor, now, now)
		if err != nil {
			return err
		}
		it := item(row)
		out = &it
		return nil
	})
	return out, err
}

// ForChat is the chat's rows still in flight, and the ones settled within
// RecentMs, oldest first.
func ForChat(ctx context.Context, q db.Sql, chatID, now int64) ([]Item, error) {
	rows, err := q.All(ctx,
		`SELECT `+cols+` FROM outbox
     WHERE chat_id = ? AND (status IN ('queued', 'sending') OR updated_at > ?)
     ORDER BY id`, chatID, now-RecentMs)
	if err != nil {
		return nil, err
	}
	out := make([]Item, 0, len(rows))
	for _, r := range rows {
		out = append(out, item(r))
	}
	return out, nil
}

// Job is a row the ingest took: where it goes and what it says.
type Job struct {
	ID      int64
	ChatJID string
	Body    string
}

// Recover ends every row left sending by a stopped ingest as failed. Called
// once on start, before the first Take.
func Recover(ctx context.Context, q db.Sql, account string, now int64) (int64, error) {
	res, err := q.Run(ctx,
		`UPDATE outbox SET status = 'failed', error = ?, updated_at = ? WHERE account_id = ? AND status = 'sending'`,
		ReasonInterrupted, now, account)
	return res.Changes, err
}

// Abandon ends rows left sending longer than SendingMs, as interrupted. The
// ingest's own Recover does the same on start, but an ingest that stopped
// sending (WA_SEND=off, the policy turned off) never starts its loop again.
func Abandon(ctx context.Context, q db.Sql, account string, now int64) (int64, error) {
	res, err := q.Run(ctx,
		`UPDATE outbox SET status = 'failed', error = ?, updated_at = ?
     WHERE account_id = ? AND status = 'sending' AND updated_at <= ?`,
		ReasonInterrupted, now, account, now-SendingMs)
	return res.Changes, err
}

// Expire fails the queued rows that waited past StaleMs.
func Expire(ctx context.Context, q db.Sql, account string, now int64) (int64, error) {
	res, err := q.Run(ctx,
		`UPDATE outbox SET status = 'failed', error = ?, updated_at = ?
     WHERE account_id = ? AND status = 'queued' AND created_at <= ?`,
		ReasonStale, now, account, now-StaleMs)
	return res.Changes, err
}

// Take claims the account's oldest queued row as sending, after failing the
// stale ones. Nil when there is none.
func Take(ctx context.Context, d db.DB, account string, now int64) (*Job, error) {
	var job *Job
	err := d.Tx(ctx, func(q db.Sql) error {
		job = nil
		if _, err := Expire(ctx, q, account, now); err != nil {
			return err
		}
		r, err := q.Get(ctx,
			`SELECT o.id, o.body, c.jid FROM outbox o JOIN chats c ON c.id = o.chat_id
       WHERE o.account_id = ? AND o.status = 'queued' ORDER BY o.id LIMIT 1`, account)
		if err != nil || r == nil {
			return err
		}
		res, err := q.Run(ctx, `UPDATE outbox SET status = 'sending', updated_at = ? WHERE id = ? AND status = 'queued'`, now, db.Int(r, "id"))
		if err != nil || res.Changes != 1 {
			return err
		}
		job = &Job{ID: db.Int(r, "id"), ChatJID: db.Str(r, "jid"), Body: db.Str(r, "body")}
		return nil
	})
	return job, err
}

// Sent records that WhatsApp took row id as waMessageID.
func Sent(ctx context.Context, q db.Sql, id int64, waMessageID string, now int64) error {
	_, err := q.Run(ctx,
		`UPDATE outbox SET status = 'sent', wa_message_id = ?, error = NULL, updated_at = ? WHERE id = ? AND status = 'sending'`,
		waMessageID, now, id)
	return err
}

// Fail records why row id didn't go.
func Fail(ctx context.Context, q db.Sql, id int64, why string, now int64) error {
	_, err := q.Run(ctx,
		`UPDATE outbox SET status = 'failed', error = ?, updated_at = ? WHERE id = ? AND status = 'sending'`,
		why, now, id)
	return err
}
