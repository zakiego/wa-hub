package store

import (
	"context"

	"github.com/zakiego/wa-hub/internal/db"
	"github.com/zakiego/wa-hub/internal/jid"
)

// Oldest is a chat's oldest message, the anchor of the next history request.
type Oldest struct {
	WaMessageID string
	FromMe      bool
	SentAt      int64
}

// BackfillTarget is one history request: the chat as the phone names it, and
// the message to page back from.
type BackfillTarget struct {
	ChatID int64
	JID    string
	Oldest Oldest
}

// BackfillOutcome is what one history request brought.
type BackfillOutcome struct {
	// Older: the page brought older messages, so the chat goes on.
	Older bool
	// Answered without Older: the phone has nothing before it, so the chat is
	// done. Neither: retry after RetryAt, done after MaxMisses.
	Answered  bool
	Now       int64
	RetryAt   int64
	MaxMisses int
}

// AvatarTarget is one profile photo lookup: the chat, and the JID to ask
// WhatsApp about.
type AvatarTarget struct {
	ChatID int64
	JID    string
}

// askJID is the address the phone keys a chat on: a DM under its LID when
// known.
func askJID(chat db.Row) string {
	if db.Str(chat, "kind") == "dm" && db.Str(chat, "lid") != "" {
		return jid.LID(db.Str(chat, "lid"))
	}
	return db.Str(chat, "jid")
}

/* ------------------------------------------------------------------ backfill */

// NextBackfill is the next chat to ask the phone about: newest chats first,
// so the ones people open soonest fill in first. A chat waiting out a retry
// is skipped until then, and a chat with no message is marked done.
func (s *Store) NextBackfill(ctx context.Context, now int64) (*BackfillTarget, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for {
		chat, err := s.db.Get(ctx,
			`SELECT id, kind, jid, lid FROM chats
           WHERE account_id = ? AND backfill = 'pending' AND coalesce(backfill_at, 0) <= ?
           ORDER BY last_message_at DESC, id DESC LIMIT 1`,
			s.account, now)
		if err != nil || chat == nil {
			return nil, err
		}
		id := db.Int(chat, "id")
		oldest, err := s.oldestOf(ctx, id)
		if err != nil {
			return nil, err
		}
		if oldest == nil {
			// Nothing to anchor a request on: the phone needs a message key.
			if _, err := s.db.Run(ctx, "UPDATE chats SET backfill = 'done', backfill_at = ? WHERE id = ?", now, id); err != nil {
				return nil, err
			}
			continue
		}
		return &BackfillTarget{ChatID: id, JID: askJID(chat), Oldest: *oldest}, nil
	}
}

// OldestMessage is a chat's oldest message, or nil when it has none.
func (s *Store) OldestMessage(ctx context.Context, chatID int64) (*Oldest, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.oldestOf(ctx, chatID)
}

func (s *Store) oldestOf(ctx context.Context, chatID int64) (*Oldest, error) {
	r, err := s.db.Get(ctx, "SELECT wa_message_id, direction, sent_at FROM messages WHERE chat_id = ? ORDER BY sent_at, id LIMIT 1", chatID)
	if err != nil || r == nil {
		return nil, err
	}
	return &Oldest{WaMessageID: db.Str(r, "wa_message_id"), FromMe: db.Str(r, "direction") == "out", SentAt: db.Int(r, "sent_at")}, nil
}

// MarkBackfill records one request's outcome.
func (s *Store) MarkBackfill(ctx context.Context, chatID int64, o BackfillOutcome) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var err error
	switch {
	case o.Older:
		_, err = s.db.Run(ctx, "UPDATE chats SET backfill_at = ?, backfill_pages = backfill_pages + 1, backfill_misses = 0 WHERE id = ?", o.Now, chatID)
	case o.Answered:
		_, err = s.db.Run(ctx, "UPDATE chats SET backfill = 'done', backfill_at = ? WHERE id = ?", o.Now, chatID)
	default:
		_, err = s.db.Run(ctx,
			`UPDATE chats SET backfill_misses = backfill_misses + 1, backfill_at = ?,
             backfill = CASE WHEN backfill_misses + 1 >= ? THEN 'done' ELSE backfill END
           WHERE id = ?`,
			o.RetryAt, o.MaxMisses, chatID)
	}
	return err
}

// BackfillDue counts the chats the backfill could ask about now: pending and
// not waiting out a retry.
func (s *Store) BackfillDue(ctx context.Context, now int64) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, err := s.db.Get(ctx, "SELECT count(*) AS n FROM chats WHERE account_id = ? AND backfill = 'pending' AND coalesce(backfill_at, 0) <= ?", s.account, now)
	return db.Int(r, "n"), err
}

// LastBackfill is when the backfill last asked the phone, as far as the
// chats show: the newest backfill_at not in the future (a miss stores its
// retry time there, which counts once it has passed). Zero when never.
func (s *Store) LastBackfill(ctx context.Context, now int64) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, err := s.db.Get(ctx, "SELECT coalesce(max(backfill_at), 0) AS t FROM chats WHERE account_id = ? AND backfill_at <= ?", s.account, now)
	return db.Int(r, "t"), err
}

/* ------------------------------------------------------------------- avatars */

// NextAvatar is the next chat whose profile photo is due: chats never asked
// first, then the newest. Only chats with a message, the ones the inbox lists.
func (s *Store) NextAvatar(ctx context.Context, now int64) (*AvatarTarget, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	chat, err := s.db.Get(ctx,
		`SELECT id, kind, jid, lid FROM chats
         WHERE account_id = ? AND avatar_next_at <= ? AND last_message_at IS NOT NULL
         ORDER BY avatar_at IS NOT NULL, last_message_at DESC, id DESC LIMIT 1`,
		s.account, now)
	if err != nil || chat == nil {
		return nil, err
	}
	return &AvatarTarget{ChatID: db.Int(chat, "id"), JID: askJID(chat)}, nil
}

// SetAvatar records WhatsApp's answer: a stored photo's key, or nil for no
// photo (unset or hidden).
func (s *Store) SetAvatar(ctx context.Context, chatID int64, key *string, now, nextAt int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Run(ctx, "UPDATE chats SET avatar_key = ?, avatar_at = ?, avatar_next_at = ? WHERE id = ?", key, now, nextAt, chatID)
	return err
}

// RetryAvatar keeps what's stored and asks again at nextAt (a timeout, a CDN
// error).
func (s *Store) RetryAvatar(ctx context.Context, chatID int64, nextAt int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Run(ctx, "UPDATE chats SET avatar_next_at = ? WHERE id = ?", nextAt, chatID)
	return err
}

/* -------------------------------------------------------------------- status */

// HistoryComplete marks the history sync over.
func (s *Store) HistoryComplete(ctx context.Context, now int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Run(ctx, "UPDATE accounts SET history_sync = 'done', history_sync_at = ? WHERE id = ?", now, s.account)
	return err
}

// SetMe records the account's own number and LID (digits or JIDs; empty
// keeps what's stored), and that whatsmeow now holds the number.
func (s *Store) SetMe(ctx context.Context, pn, lid string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Run(ctx, "UPDATE accounts SET me_wa_id = coalesce(?, me_wa_id), me_lid = coalesce(?, me_lid), source = 'whatsmeow' WHERE id = ?",
		nullable(jid.Digits(pn)), nullable(jid.Digits(lid)), s.account)
	return err
}

// SetSocket records a socket state change. Written at once, since it's what
// /health reports.
func (s *Store) SetSocket(ctx context.Context, socket string, detail *string, now int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.inTx(ctx, func(t *tx) error {
		if _, err := t.q.Run(t.ctx,
			`INSERT INTO health (account_id, socket, socket_at, detail) VALUES (?, ?, ?, ?)
           ON CONFLICT (account_id) DO UPDATE SET socket = excluded.socket, socket_at = excluded.socket_at, detail = excluded.detail`,
			t.s.account, socket, now, detail); err != nil {
			return err
		}
		_, err := t.q.Run(t.ctx, "UPDATE accounts SET status = ?, status_reason = ?, status_at = ? WHERE id = ?", socket, detail, now, t.s.account)
		return err
	})
	return err
}

// Heartbeat records that the ingest process is alive. It doesn't wait for the
// store's turn, only for the database's: a history chunk holds the turn for as
// long as all its transactions take, and the process is alive meanwhile.
func (s *Store) Heartbeat(ctx context.Context, now int64) error {
	_, err := s.db.Run(ctx,
		`INSERT INTO health (account_id, socket, socket_at, heartbeat_at) VALUES (?, 'unknown', ?, ?)
         ON CONFLICT (account_id) DO UPDATE SET heartbeat_at = excluded.heartbeat_at`,
		s.account, now, now)
	return err
}
