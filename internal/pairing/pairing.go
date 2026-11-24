// Package pairing is the relink handshake between the dashboard and a parked
// ingest, through the account's own database (the two never talk directly,
// ADR 0003):
//
//  1. The app writes a request with the number (Create), only for a socket
//     parked for a reason a new pairing fixes (Relinkable).
//  2. The ingest polls while parked, takes the request (Take), dials, asks
//     WhatsApp for a pairing code and writes it back (SetCode).
//  3. The dashboard polls the row and shows the code. Once the phone links,
//     the ingest ends the request as paired (Finish). A request also ends as
//     failed, expired (RequestTTLMs) or cancelled.
//
// One row per account, so only one pairing is ever in flight for it. The
// number and the code are cleared when a request ends, so the database
// never keeps them past it. WA_PAIR_NUMBER still works beside this.
package pairing

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"strings"

	"github.com/zakiego/wa-hub/internal/db"
)

const (
	// RequestTTLMs is how long a request may take from the click to a linked
	// phone: room for a few codes.
	RequestTTLMs int64 = 10 * 60_000
	// CodeTTLMs is how long a code is shown as valid. WhatsApp gives no expiry
	// with it; whatsmeow's first QR window is 60 s, and the ingest asks for a
	// new code by itself when the socket closes unpaired.
	CodeTTLMs int64 = 60_000
	// PollMs is how often a parked or pairing ingest looks for a request.
	PollMs int64 = 5_000
)

// Request statuses. Requested, Taken and Code are active; the rest are ended.
const (
	StatusRequested = "requested"
	StatusTaken     = "taken"
	StatusCode      = "code"
	StatusPaired    = "paired"
	StatusFailed    = "failed"
	StatusExpired   = "expired"
	StatusCancelled = "cancelled"
)

// Park reasons the ingest records that a new pairing fixes. The health row
// carries them, which is how the app tells a relinkable park from one a
// person must look at first (restricted, outdated client, replaced).
const (
	ReasonLoggedOut     = "logged out: the phone unlinked this device"
	ReasonNotPaired     = "not paired: link it from the dashboard's Status page, or set WA_PAIR_NUMBER and restart its ingest container"
	ReasonPairingFailed = "pairing failed" // a prefix: the ingest adds how and what to do
	ReasonExpired       = "pairing request expired before the phone linked"
	ReasonCancelled     = "pairing cancelled from the dashboard"
)

var relinkable = []string{ReasonLoggedOut, "not paired", ReasonPairingFailed, ReasonExpired, ReasonCancelled}

// Relinkable reports whether a socket in this state, with this park reason,
// may be paired again from the dashboard.
func Relinkable(socket string, detail *string) bool {
	if socket != "parked" || detail == nil {
		return false
	}
	for _, p := range relinkable {
		if strings.HasPrefix(*detail, p) {
			return true
		}
	}
	return false
}

// Request is the account's pair request row.
type Request struct {
	ID            string  `json:"id"`
	Status        string  `json:"status"`
	Phone         *string `json:"phone"`
	Code          *string `json:"code"`
	CodeAt        *int64  `json:"codeAt"`
	CodeExpiresAt *int64  `json:"codeExpiresAt"`
	Detail        *string `json:"detail"`
	Actor         string  `json:"actor"`
	CreatedAt     int64   `json:"createdAt"`
	ExpiresAt     int64   `json:"expiresAt"`
	UpdatedAt     int64   `json:"updatedAt"`
}

// Active reports whether the request is still in flight.
func (r *Request) Active() bool {
	return r != nil && (r.Status == StatusRequested || r.Status == StatusTaken || r.Status == StatusCode)
}

const activeSQL = `status IN ('requested', 'taken', 'code')`

func fromRow(r db.Row) *Request {
	if r == nil {
		return nil
	}
	return &Request{
		ID:            db.Str(r, "id"),
		Status:        db.Str(r, "status"),
		Phone:         db.StrP(r, "phone"),
		Code:          db.StrP(r, "code"),
		CodeAt:        db.IntP(r, "code_at"),
		CodeExpiresAt: db.IntP(r, "code_expires_at"),
		Detail:        db.StrP(r, "detail"),
		Actor:         db.Str(r, "actor"),
		CreatedAt:     db.Int(r, "created_at"),
		ExpiresAt:     db.Int(r, "expires_at"),
		UpdatedAt:     db.Int(r, "updated_at"),
	}
}

// Get is the account's request as stored, or nil.
func Get(ctx context.Context, q db.Sql, account string) (*Request, error) {
	r, err := q.Get(ctx, "SELECT * FROM pair_requests WHERE account_id = ?", account)
	if err != nil {
		return nil, err
	}
	return fromRow(r), nil
}

// Sweep ends an active request past its deadline as expired, clearing the
// number and the code. It writes only when there is one, and returns the
// row as it stands after.
func Sweep(ctx context.Context, q db.Sql, account string, now int64) (*Request, error) {
	r, err := Get(ctx, q, account)
	if err != nil || !r.Active() || now < r.ExpiresAt {
		return r, err
	}
	if _, err := q.Run(ctx,
		`UPDATE pair_requests SET status = 'expired', phone = NULL, code = NULL, detail = ?, updated_at = ?
     WHERE account_id = ? AND id = ? AND `+activeSQL,
		ReasonExpired, now, account, r.ID); err != nil {
		return nil, err
	}
	return Get(ctx, q, account)
}

func newID() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Create replaces the account's request with a fresh one for phone (digits,
// see NormalizePhone). A request still in flight is superseded: the ingest
// sees the new id and starts over with it.
func Create(ctx context.Context, q db.Sql, account, phone, actor string, now int64) (*Request, error) {
	id := newID()
	if _, err := q.Run(ctx,
		`INSERT INTO pair_requests (account_id, id, status, phone, actor, created_at, expires_at, updated_at)
     VALUES (?, ?, 'requested', ?, ?, ?, ?, ?)
     ON CONFLICT (account_id) DO UPDATE SET id = excluded.id, status = excluded.status, phone = excluded.phone,
       code = NULL, code_at = NULL, code_expires_at = NULL, detail = NULL, actor = excluded.actor,
       created_at = excluded.created_at, expires_at = excluded.expires_at, updated_at = excluded.updated_at`,
		account, id, phone, actor, now, now+RequestTTLMs, now); err != nil {
		return nil, err
	}
	return Get(ctx, q, account)
}

// Cancel ends request id as cancelled if it is still in flight. False when
// it isn't (ended already, or superseded).
func Cancel(ctx context.Context, q db.Sql, account, id string, now int64) (bool, error) {
	res, err := q.Run(ctx,
		`UPDATE pair_requests SET status = 'cancelled', phone = NULL, code = NULL, detail = ?, updated_at = ?
     WHERE account_id = ? AND id = ? AND `+activeSQL,
		ReasonCancelled, now, account, id)
	return res.Changes == 1, err
}

// Take claims the account's active request for the ingest: a new one, or
// one a stopped ingest had taken before (it then starts over on a new
// socket). Nil when there is none, or it has expired (Sweep ends it).
func Take(ctx context.Context, q db.Sql, account string, now int64) (*Request, error) {
	r, err := Sweep(ctx, q, account, now)
	if err != nil || !r.Active() || r.Phone == nil {
		return nil, err
	}
	res, err := q.Run(ctx,
		`UPDATE pair_requests SET status = 'taken', code = NULL, code_at = NULL, code_expires_at = NULL, updated_at = ?
     WHERE account_id = ? AND id = ? AND status = ?`,
		now, account, r.ID, r.Status)
	if err != nil || res.Changes != 1 {
		return nil, err
	}
	got, err := Get(ctx, q, account)
	if err != nil || got == nil || got.ID != r.ID || got.Status != StatusTaken {
		// Replaced between the claim and the read: the next poll takes the new one.
		return nil, err
	}
	return got, nil
}

// SetCode records the pairing code WhatsApp gave for request id.
func SetCode(ctx context.Context, q db.Sql, account, id, code string, now int64) error {
	_, err := q.Run(ctx,
		`UPDATE pair_requests SET status = 'code', code = ?, code_at = ?, code_expires_at = ?, detail = NULL, updated_at = ?
     WHERE account_id = ? AND id = ? AND status IN ('taken', 'code')`,
		code, now, now+CodeTTLMs, now, account, id)
	return err
}

// Waiting marks request id as waiting for its next code, with why the last
// one didn't link.
func Waiting(ctx context.Context, q db.Sql, account, id, detail string, now int64) error {
	_, err := q.Run(ctx,
		`UPDATE pair_requests SET status = 'taken', code = NULL, code_at = NULL, code_expires_at = NULL, detail = ?, updated_at = ?
     WHERE account_id = ? AND id = ? AND status IN ('taken', 'code')`,
		nullable(detail), now, account, id)
	return err
}

// Finish ends request id with status (paired, failed or expired), clearing
// the number and the code.
func Finish(ctx context.Context, q db.Sql, account, id, status, detail string, now int64) error {
	if status != StatusPaired && status != StatusFailed && status != StatusExpired {
		return errors.New("pairing: Finish takes paired, failed or expired")
	}
	_, err := q.Run(ctx,
		`UPDATE pair_requests SET status = ?, phone = NULL, code = NULL, detail = ?, updated_at = ?
     WHERE account_id = ? AND id = ? AND `+activeSQL,
		status, nullable(detail), now, account, id)
	return err
}

// Masked keeps a number's country code and last four digits, for logs.
func Masked(phone string) string {
	if len(phone) <= 6 {
		return "…"
	}
	return phone[:2] + "…" + phone[len(phone)-4:]
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// Queue is one account's requests, for the ingest.
type Queue struct {
	DB db.DB
}

func (p Queue) Take(ctx context.Context, now int64) (*Request, error) {
	return Take(ctx, p.DB, p.DB.Account(), now)
}

func (p Queue) Current(ctx context.Context, now int64) (*Request, error) {
	return Sweep(ctx, p.DB, p.DB.Account(), now)
}

func (p Queue) SetCode(ctx context.Context, id, code string, now int64) error {
	return SetCode(ctx, p.DB, p.DB.Account(), id, code, now)
}

func (p Queue) Waiting(ctx context.Context, id, detail string, now int64) error {
	return Waiting(ctx, p.DB, p.DB.Account(), id, detail, now)
}

func (p Queue) Finish(ctx context.Context, id, status, detail string, now int64) error {
	return Finish(ctx, p.DB, p.DB.Account(), id, status, detail, now)
}
