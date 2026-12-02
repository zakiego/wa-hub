// Package store writes normalized whatsmeow events into the inbox database.
// Every entry point records the raw payload first, is idempotent on the
// WhatsApp message id, and runs one at a time, so a replay of raw_events into
// a fresh database rebuilds the same inbox. Ported from src/ingest/store.ts.
//
// Lumbung holds its single writer for a whole interactive transaction, and
// every statement is a round trip, so a big history chunk is applied in
// transactions of at most TxMessages messages instead of one. A crash between
// two of them leaves the raw row unprocessed, and replaying it skips what
// already landed.
//
// Code inside a transaction uses only the tx it was handed, never s.db (see
// the db package comment): calling the DB from inside its own Tx deadlocks.
package store

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"

	"go.mau.fi/whatsmeow/proto/waHistorySync"

	"github.com/zakiego/wa-hub/internal/db"
	"github.com/zakiego/wa-hub/internal/event"
	"github.com/zakiego/wa-hub/internal/jid"
	"github.com/zakiego/wa-hub/internal/normalize"
)

// TxMessages is the most messages one transaction applies. Lumbung holds its
// one writer for a whole transaction and each statement is a paced request,
// so a small chunk keeps the api's triage writes from waiting behind a
// history sync.
const TxMessages = 10

// Result is what applying one event did. Media holds the media rows queued
// for download at once.
type Result struct {
	Inserted, Skipped, Patched int
	Media                      []int64
}

func (r *Result) add(o Result) {
	r.Inserted += o.Inserted
	r.Skipped += o.Skipped
	r.Patched += o.Patched
	r.Media = append(r.Media, o.Media...)
}

// Store is one account's archive writer.
type Store struct {
	db      db.DB
	account string
	// What this account keeps (ADR 0005): groups, and whether media
	// downloads at once (all), waits until asked (on-demand) or is never kept
	// (none).
	groups bool
	media  string
	skip   []string
	// mu replaces Node's promise queue: one entry point at a time.
	mu sync.Mutex
}

// New is a store on d with the account's policy.
func New(d db.DB, groups bool, media string) *Store {
	return &Store{db: d, account: d.Account(), groups: groups, media: media}
}

// SkipKinds makes the store keep only the facts of these media kinds, as
// policy none does for every kind (the account's policy.skip).
func (s *Store) SkipKinds(kinds []string) *Store {
	s.skip = kinds
	return s
}

// DB is the database the store writes.
func (s *Store) DB() db.DB { return s.db }

// tx is one open transaction: the statements, the chats it touched, and what
// it did. A Lumbung transaction may run its callback again, so all of this
// starts fresh on every attempt.
type tx struct {
	s       *Store
	ctx     context.Context
	q       db.Sql
	touched map[int64]bool
	res     Result
}

// inTx runs fn in one write transaction, with the chats it touched derived
// again before it commits.
func (s *Store) inTx(ctx context.Context, fn func(t *tx) error) (Result, error) {
	var out Result
	err := s.db.Tx(ctx, func(q db.Sql) error {
		t := &tx{s: s, ctx: ctx, q: q, touched: map[int64]bool{}}
		if err := fn(t); err != nil {
			return err
		}
		ids := make([]int64, 0, len(t.touched))
		for id := range t.touched {
			ids = append(ids, id)
		}
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		for _, id := range ids {
			if err := t.refresh(id); err != nil {
				return err
			}
		}
		out = t.res
		return nil
	})
	if err != nil {
		return Result{}, err
	}
	return out, nil
}

// Ingest stores one event raw, then applies it. A failure to apply leaves
// the raw row with its error and processed_at null, for replay once the bug
// is fixed. payload is stored as it is.
func (s *Store) Ingest(ctx context.Context, kind string, payload []byte, now int64) (Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rawID, err := s.record(ctx, kind, payload, now)
	if err != nil {
		return Result{}, err
	}
	return s.applyRecorded(ctx, rawID, kind, payload, now)
}

// Record stores one event raw and returns its id without applying it. The
// ingest calls it as an event arrives, before the event waits in memory, so
// a stop can't lose it: ApplyPending applies it on the next start. It doesn't
// wait for the store's turn, only for the database's, so a long history
// apply never holds up the socket.
func (s *Store) Record(ctx context.Context, kind string, payload []byte, now int64) (int64, error) {
	return s.record(ctx, kind, payload, now)
}

func (s *Store) record(ctx context.Context, kind string, payload []byte, now int64) (int64, error) {
	row, err := s.db.Get(ctx, "INSERT INTO raw_events (kind, received_at, payload) VALUES (?, ?, ?) RETURNING id", kind, now, string(payload))
	if err != nil {
		return 0, err
	}
	return db.Int(row, "id"), nil
}

// ApplyRecorded applies an event Record stored, and marks its raw row
// processed, or failed with the error.
func (s *Store) ApplyRecorded(ctx context.Context, rawID int64, kind string, payload []byte, now int64) (Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.applyRecorded(ctx, rawID, kind, payload, now)
}

func (s *Store) applyRecorded(ctx context.Context, rawID int64, kind string, payload []byte, now int64) (Result, error) {
	res, err := s.apply(ctx, kind, payload, now, &rawID)
	if err != nil {
		// A stop cut the apply short: the payload isn't at fault, so the row
		// stays pending for the next start instead of being marked failed.
		if ctx.Err() != nil {
			return res, err
		}
		_, _ = s.db.Run(context.WithoutCancel(ctx), "UPDATE raw_events SET error = ? WHERE id = ?", err.Error(), rawID)
		return res, err
	}
	if _, err := s.db.Run(ctx, "UPDATE raw_events SET processed_at = ? WHERE id = ?", now, rawID); err != nil {
		return res, err
	}
	return res, nil
}

// LastRawID is the newest raw row's id, 0 when there is none.
func (s *Store) LastRawID(ctx context.Context) (int64, error) {
	row, err := s.db.Get(ctx, "SELECT coalesce(max(id), 0) AS id FROM raw_events")
	if err != nil {
		return 0, err
	}
	return db.Int(row, "id"), nil
}

// ApplyPending applies, in id order, the raw rows up to upTo that were
// recorded but never applied (processed_at and error both null): events a
// stop cut off while they waited in the ingest's queue. Each row is applied
// at its received_at, as replay does, and one at a time, so live events
// interleave with them. A row that fails keeps its error and is skipped.
// Only wm.* rows are taken: rows the Node ingest left stay as they are
// (ADR 0007).
// each, when set, sees every applied row's result.
func (s *Store) ApplyPending(ctx context.Context, upTo int64, each func(Result)) (applied, failed int, err error) {
	var after int64
	for {
		// One row per request: a history payload can be megabytes.
		row, err := s.db.Get(ctx, "SELECT id, kind, received_at, payload FROM raw_events WHERE id > ? AND id <= ? AND processed_at IS NULL AND error IS NULL AND kind LIKE 'wm.%' ORDER BY id LIMIT 1", after, upTo)
		if err != nil {
			return applied, failed, err
		}
		if row == nil {
			return applied, failed, nil
		}
		after = db.Int(row, "id")
		res, err := s.ApplyRecorded(ctx, after, db.Str(row, "kind"), []byte(db.Str(row, "payload")), db.Int(row, "received_at"))
		if err != nil {
			if ctx.Err() != nil {
				return applied, failed, ctx.Err()
			}
			failed++
			continue
		}
		applied++
		if each != nil {
			each(res)
		}
	}
}

// Apply applies one event without storing it raw.
func (s *Store) Apply(ctx context.Context, kind string, payload []byte, now int64, rawID *int64) (Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.apply(ctx, kind, payload, now, rawID)
}

func (s *Store) apply(ctx context.Context, kind string, payload []byte, now int64, rawID *int64) (Result, error) {
	res := Result{Media: []int64{}}
	switch kind {
	case event.KindMessage:
		outs, err := outsOf(kind, payload, now)
		if err != nil {
			return res, err
		}
		err = s.applyMessages(ctx, outs, "live", now, rawID, &res, hooks{})
		return res, err
	case event.KindHistory:
		h, part, parts, err := event.DecodeHistory(payload)
		if err != nil {
			return res, err
		}
		outs := historyOuts(h, now)
		if err := s.historyFirst(ctx, h, now, &res); err != nil {
			return res, err
		}
		err = s.applyMessages(ctx, outs, "history", now, rawID, &res, hooks{
			// Last, so a crash partway through and a replay count the chunk once.
			last: func(t *tx) error { return t.historyProgress(h, part, parts, len(outs), now) },
		})
		return res, err
	}
	var apply func(t *tx) error
	switch kind {
	case event.KindContact:
		var c event.Contact
		if err := decode(kind, payload, &c); err != nil {
			return res, err
		}
		apply = func(t *tx) error { return t.applyContact(c, now) }
	case event.KindLIDMapping:
		var m event.LIDMapping
		if err := decode(kind, payload, &m); err != nil {
			return res, err
		}
		apply = func(t *tx) error { return t.learnFrom(m.LID, m.PN, now) }
	case event.KindPushName, event.KindBizName:
		var n event.Name
		if err := decode(kind, payload, &n); err != nil {
			return res, err
		}
		apply = func(t *tx) error { return t.applyName(kind, n, now) }
	case event.KindGroup:
		var g event.Group
		if err := decode(kind, payload, &g); err != nil {
			return res, err
		}
		apply = func(t *tx) error {
			if jid.Kind(g.JID) == jid.KindGroup && g.Subject != "" {
				return t.setGroupTitle(g.JID, g.Subject, &now)
			}
			return nil
		}
	default:
		return res, fmt.Errorf("store: unknown event kind %q", kind)
	}
	out, err := s.inTx(ctx, apply)
	res.add(out)
	return res, err
}

// outsOf normalizes the messages in one wm.message or wm.history_sync event.
func outsOf(kind string, payload []byte, now int64) ([]normalize.Out, error) {
	switch kind {
	case event.KindMessage:
		info, m, err := event.DecodeMessage(payload)
		if err != nil {
			return nil, err
		}
		return []normalize.Out{normalize.Live(info, m, now)}, nil
	case event.KindHistory:
		h, _, _, err := event.DecodeHistory(payload)
		if err != nil {
			return nil, err
		}
		return historyOuts(h, now), nil
	}
	return nil, fmt.Errorf("store: %q carries no messages", kind)
}

// historyOuts normalizes every message in a history sync.
func historyOuts(h *waHistorySync.HistorySync, now int64) []normalize.Out {
	var outs []normalize.Out
	for _, c := range h.GetConversations() {
		for _, hm := range c.GetMessages() {
			if w := hm.GetMessage(); w != nil {
				outs = append(outs, normalize.Historical(c.GetID(), w, now))
			}
		}
	}
	return outs
}

func decode(kind string, payload []byte, v any) error {
	if err := json.Unmarshal(payload, v); err != nil {
		return fmt.Errorf("%s: %w", kind, err)
	}
	return nil
}

type hooks struct {
	last func(t *tx) error
}

// applyMessages applies outs in transactions of TxMessages, oldest first.
// History arrives newest first; the reply state is derived per chat anyway,
// but inserting oldest first keeps pending patches and quotes in order.
func (s *Store) applyMessages(ctx context.Context, outs []normalize.Out, mode string, now int64, rawID *int64, res *Result, h hooks) error {
	sort.SliceStable(outs, func(i, j int) bool { return outs[i].SentAt() < outs[j].SentAt() })
	if mode == "history" {
		var err error
		if outs, err = s.dropKnown(ctx, outs, res); err != nil {
			return err
		}
	}
	var chunks [][]normalize.Out
	for i := 0; i < len(outs); i += TxMessages {
		chunks = append(chunks, outs[i:min(i+TxMessages, len(outs))])
	}
	if len(chunks) == 0 {
		chunks = append(chunks, nil)
	}
	for i, chunk := range chunks {
		out, err := s.inTx(ctx, func(t *tx) error {
			for _, o := range chunk {
				switch o.Kind {
				case normalize.KindSkip:
					t.res.Skipped++
				case normalize.KindMessage:
					inserted, mediaID, err := t.insertMessage(o.Message, mode, now, rawID)
					if err != nil {
						return err
					}
					if inserted {
						t.res.Inserted++
						if mediaID != nil {
							t.res.Media = append(t.res.Media, *mediaID)
						}
					} else {
						t.res.Skipped++
					}
				default:
					if err := t.applyPatch(o); err != nil {
						return err
					}
				}
			}
			if i == len(chunks)-1 && h.last != nil {
				return h.last(t)
			}
			return nil
		})
		if err != nil {
			return err
		}
		res.add(out)
	}
	return nil
}

// KnownBatch is how many message ids one lookup asks about.
const KnownBatch = 200

// dropKnown takes out the history messages already stored, counted as
// skipped, so a chunk that comes again (a re-pair resends the whole history,
// and a restart applies the current chunk from its start) costs one lookup
// per KnownBatch messages instead of a transaction's worth of statements per
// message. A known message that is revoked stays, to mark it. Inserting it
// would have done nothing else: the insert is ON CONFLICT DO NOTHING, and
// the chat, sender and LID pair it names were taken in when it first landed.
// Only the store writes messages, and it holds its turn, so nothing lands
// between the lookup and the transactions.
func (s *Store) dropKnown(ctx context.Context, outs []normalize.Out, res *Result) ([]normalize.Out, error) {
	var ids []string
	for _, o := range outs {
		if o.Kind == normalize.KindMessage && !o.Message.Revoked {
			ids = append(ids, o.Message.WaMessageID)
		}
	}
	known := map[string]bool{}
	for i := 0; i < len(ids); i += KnownBatch {
		batch := ids[i:min(i+KnownBatch, len(ids))]
		args := make([]any, 0, len(batch)+1)
		args = append(args, s.account)
		for _, id := range batch {
			args = append(args, id)
		}
		rows, err := s.db.All(ctx, "SELECT wa_message_id FROM messages WHERE account_id = ? AND wa_message_id IN (?"+strings.Repeat(", ?", len(batch)-1)+")", args...)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			known[db.Str(r, "wa_message_id")] = true
		}
	}
	if len(known) == 0 {
		return outs, nil
	}
	kept := outs[:0:0]
	for _, o := range outs {
		if o.Kind == normalize.KindMessage && !o.Message.Revoked && known[o.Message.WaMessageID] {
			res.Skipped++
			continue
		}
		kept = append(kept, o)
	}
	return kept, nil
}

/* ------------------------------------------------------------------ messages */

// nullable binds "" as NULL.
func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func (t *tx) insertMessage(m *normalize.Message, mode string, now int64, rawID *int64) (bool, *int64, error) {
	chatID, err := t.resolve(m.Chat, now)
	if err != nil || chatID == nil {
		return false, nil, err
	}
	if err := t.rememberSender(m, now); err != nil {
		return false, nil, err
	}
	origin := "history"
	if mode != "history" {
		origin = "customer"
		if m.FromMe {
			origin = "phone_app"
		}
	}
	direction := "in"
	if m.FromMe {
		direction = "out"
	}
	var revokedAt any
	if m.Revoked {
		revokedAt = m.SentAt
	}
	row, err := t.q.Get(t.ctx,
		`INSERT INTO messages (account_id, chat_id, wa_message_id, direction, origin, sender_jid, sender_name, type, body,
         quoted_wa_message_id, reaction_emoji, reaction_to, sent_at, received_at, revoked_at, raw_event_id)
       VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
       ON CONFLICT (account_id, wa_message_id) DO NOTHING
       RETURNING id`,
		t.s.account, *chatID, m.WaMessageID, direction, origin, m.SenderJID, m.SenderName, m.Type, m.Body,
		m.Quoted, m.ReactionEmoji, m.ReactionTo, m.SentAt, now, revokedAt, rawID,
	)
	if err != nil {
		return false, nil, err
	}
	if row == nil {
		// Seen before. A history stub can still tell us it was revoked since.
		if m.Revoked {
			if _, err := t.q.Run(t.ctx, "UPDATE messages SET revoked_at = coalesce(revoked_at, ?) WHERE account_id = ? AND wa_message_id = ?",
				m.SentAt, t.s.account, m.WaMessageID); err != nil {
				return false, nil, err
			}
		}
		return false, nil, nil
	}
	msgID := db.Int(row, "id")
	t.touched[*chatID] = true

	var mediaID *int64
	if md := m.Media; md != nil {
		if mediaID, err = t.insertMedia(msgID, md, mode); err != nil {
			return false, nil, err
		}
	}

	// Edits or revokes that arrived before their target.
	patches, err := t.q.All(t.ctx, "SELECT id, kind, body, at FROM pending_patches WHERE account_id = ? AND wa_message_id = ? ORDER BY at",
		t.s.account, m.WaMessageID)
	if err != nil {
		return false, nil, err
	}
	for _, p := range patches {
		if db.Str(p, "kind") == "edit" {
			err = t.editMessage(m.WaMessageID, db.StrP(p, "body"), db.Int(p, "at"))
		} else {
			err = t.revokeMessage(m.WaMessageID, db.Int(p, "at"))
		}
		if err != nil {
			return false, nil, err
		}
		if _, err := t.q.Run(t.ctx, "DELETE FROM pending_patches WHERE id = ?", db.Int(p, "id")); err != nil {
			return false, nil, err
		}
	}
	return true, mediaID, nil
}

// insertMedia adds the media row for message msgID under the account's media
// policy (ADR 0005): all queues it now, on-demand waits as deferred until
// someone reads it, none keeps only the facts. It returns the media id when
// the row is queued for download.
func (t *tx) insertMedia(msgID int64, md *normalize.Media, mode string) (*int64, error) {
	skipped := slices.Contains(t.s.skip, md.Kind)
	keep := t.s.media != "none" && !skipped
	status := "placeholder"
	switch {
	case t.s.media == "all":
		status = "pending"
	case keep:
		status = "deferred"
	}
	priority := 1
	if mode == "live" {
		priority = 0
	}
	var source, errText any
	if keep {
		source = string(md.Source)
	} else if skipped {
		errText = "not kept: the account's media policy skips " + md.Kind
	} else {
		errText = "not kept: the account's media policy is none"
	}
	mrow, err := t.q.Get(t.ctx,
		`INSERT INTO media (message_id, kind, mime, bytes, filename, seconds, width, height, voice_note, priority, source, status, error)
       VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING id`,
		msgID, md.Kind, md.Mime, md.Bytes, md.Filename, md.Seconds, md.Width, md.Height, md.VoiceNote, priority, source, status, errText,
	)
	if err != nil {
		return nil, err
	}
	if status != "pending" {
		return nil, nil
	}
	id := db.Int(mrow, "id")
	return &id, nil
}

func (t *tx) applyPatch(o normalize.Out) error {
	exists, err := t.q.Get(t.ctx, "SELECT id, chat_id FROM messages WHERE account_id = ? AND wa_message_id = ?", t.s.account, o.TargetID)
	if err != nil {
		return err
	}
	if exists == nil {
		dup, err := t.q.Get(t.ctx, "SELECT 1 FROM pending_patches WHERE account_id = ? AND wa_message_id = ? AND kind = ? AND at = ?",
			t.s.account, o.TargetID, o.Kind, o.At)
		if err != nil {
			return err
		}
		if dup == nil {
			var body *string
			if o.Kind == normalize.KindEdit {
				body = o.Body
			}
			if _, err := t.q.Run(t.ctx, "INSERT INTO pending_patches (account_id, wa_message_id, kind, body, at) VALUES (?, ?, ?, ?, ?)",
				t.s.account, o.TargetID, o.Kind, body, o.At); err != nil {
				return err
			}
		}
		t.res.Patched++
		return nil
	}
	if o.Kind == normalize.KindEdit {
		err = t.editMessage(o.TargetID, o.Body, o.At)
	} else {
		err = t.revokeMessage(o.TargetID, o.At)
	}
	if err != nil {
		return err
	}
	t.touched[db.Int(exists, "chat_id")] = true
	t.res.Patched++
	return nil
}

// editMessage: the latest text wins; the text before the first edit is kept once.
func (t *tx) editMessage(waMessageID string, body *string, at int64) error {
	_, err := t.q.Run(t.ctx,
		`UPDATE messages SET
         original_body = CASE WHEN original_body IS NULL AND edited_at IS NULL THEN body ELSE original_body END,
         body = ?, edited_at = ?
       WHERE account_id = ? AND wa_message_id = ? AND (edited_at IS NULL OR edited_at < ?)`,
		body, at, t.s.account, waMessageID, at)
	return err
}

// revokeMessage keeps the row and its body; the dashboard shows it marked.
func (t *tx) revokeMessage(waMessageID string, at int64) error {
	_, err := t.q.Run(t.ctx, "UPDATE messages SET revoked_at = coalesce(revoked_at, ?) WHERE account_id = ? AND wa_message_id = ?",
		at, t.s.account, waMessageID)
	return err
}

/* --------------------------------------------------------------------- chats */

func (t *tx) chatBy(column, value string) (db.Row, error) {
	return t.q.Get(t.ctx, "SELECT * FROM chats WHERE account_id = ? AND "+column+" = ? ORDER BY id LIMIT 1", t.s.account, value)
}

// ResolveChat is the chat a message belongs to, created on first sight. nil
// means the account keeps no such chat.
func (s *Store) ResolveChat(ctx context.Context, ref normalize.ChatRef, now int64) (*int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var id *int64
	_, err := s.inTx(ctx, func(t *tx) (err error) {
		id, err = t.resolve(ref, now)
		return err
	})
	return id, err
}

// resolve keys a DM on the phone number when known, so a LID chat and a
// phone chat for one person end up one row.
func (t *tx) resolve(ref normalize.ChatRef, now int64) (*int64, error) {
	if ref.Kind == "group" {
		// groups: false drops the chat and every message in it (ADR 0005).
		if !t.s.groups {
			return nil, nil
		}
		found, err := t.chatBy("jid", ref.JID)
		if err != nil {
			return nil, err
		}
		if found != nil {
			id := db.Int(found, "id")
			return &id, nil
		}
		row, err := t.q.Get(t.ctx, "INSERT INTO chats (account_id, kind, jid, created_at) VALUES (?, 'group', ?, ?) RETURNING id", t.s.account, ref.JID, now)
		if err != nil {
			return nil, err
		}
		id := db.Int(row, "id")
		return &id, nil
	}
	pn, lid := ref.PN, ref.LID
	if pn == "" && lid == "" {
		return nil, nil
	}
	var err error
	if pn != "" && lid != "" {
		if err := t.learn(lid, pn, now); err != nil {
			return nil, err
		}
	}
	if pn == "" {
		if pn, err = t.pnForLID(lid); err != nil {
			return nil, err
		}
	}
	if lid == "" {
		if lid, err = t.lidForPN(pn); err != nil {
			return nil, err
		}
	}

	var found db.Row
	if pn != "" {
		if found, err = t.chatBy("wa_id", pn); err != nil {
			return nil, err
		}
	}
	if found == nil && lid != "" {
		if found, err = t.chatBy("lid", lid); err != nil {
			return nil, err
		}
	}
	if found != nil {
		id := db.Int(found, "id")
		if (pn != "" && found["wa_id"] == nil) || (lid != "" && found["lid"] == nil) {
			j := db.Str(found, "jid")
			if pn != "" {
				j = jid.PN(pn)
			}
			if _, err := t.q.Run(t.ctx, "UPDATE chats SET wa_id = coalesce(wa_id, ?), lid = coalesce(lid, ?), jid = ? WHERE id = ?",
				nullable(pn), nullable(lid), j, id); err != nil {
				return nil, err
			}
		}
		return &id, nil
	}
	j := jid.LID(lid)
	if pn != "" {
		j = jid.PN(pn)
	}
	row, err := t.q.Get(t.ctx, "INSERT INTO chats (account_id, kind, jid, wa_id, lid, created_at) VALUES (?, 'dm', ?, ?, ?, ?) RETURNING id",
		t.s.account, j, nullable(pn), nullable(lid), now)
	if err != nil {
		return nil, err
	}
	id := db.Int(row, "id")
	return &id, nil
}

func (t *tx) pnForLID(lid string) (string, error) {
	r, err := t.q.Get(t.ctx, "SELECT pn FROM lid_map WHERE lid = ?", lid)
	return db.Str(r, "pn"), err
}

func (t *tx) lidForPN(pn string) (string, error) {
	r, err := t.q.Get(t.ctx, "SELECT lid FROM lid_map WHERE pn = ? ORDER BY learned_at DESC LIMIT 1", pn)
	return db.Str(r, "lid"), err
}

// learnFrom takes a pair in any shape WhatsApp gives it: digits or JIDs.
// The LID side must be a LID JID or bare digits.
func (t *tx) learnFrom(lidIn, pnIn string, now int64) error {
	lid, pn := jid.Digits(lidIn), jid.Digits(pnIn)
	if lid == "" || pn == "" {
		return nil
	}
	if jid.Kind(lidIn) != jid.KindLID && lidIn != lid {
		return nil
	}
	return t.learn(lid, pn, now)
}

// LearnMapping applies a LID and phone pair on its own.
func (s *Store) LearnMapping(ctx context.Context, lid, pn string, now int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.inTx(ctx, func(t *tx) error { return t.learnFrom(lid, pn, now) })
	return err
}

// learn records a pair. When it arrives after both a LID chat and a phone
// chat exist for the person, the LID chat folds into the phone chat: its
// messages, notes and refs move, the newer triage state wins, and the reply
// state is derived again.
func (t *tx) learn(lid, pn string, now int64) error {
	known, err := t.pnForLID(lid)
	if err != nil {
		return err
	}
	if known != pn {
		if _, err := t.q.Run(t.ctx,
			"INSERT INTO lid_map (lid, pn, learned_at) VALUES (?, ?, ?) ON CONFLICT (lid) DO UPDATE SET pn = excluded.pn, learned_at = excluded.learned_at",
			lid, pn, now); err != nil {
			return err
		}
	}
	lidChat, err := t.q.Get(t.ctx, "SELECT * FROM chats WHERE account_id = ? AND kind = 'dm' AND lid = ? AND wa_id IS NULL", t.s.account, lid)
	if err != nil {
		return err
	}
	pnChat, err := t.chatBy("wa_id", pn)
	if err != nil {
		return err
	}
	switch {
	case lidChat != nil && pnChat != nil && db.Int(lidChat, "id") != db.Int(pnChat, "id"):
		err = t.mergeChats(lidChat, pnChat, lid)
	case lidChat != nil && pnChat == nil:
		_, err = t.q.Run(t.ctx, "UPDATE chats SET wa_id = ?, jid = ? WHERE id = ?", pn, jid.PN(pn), db.Int(lidChat, "id"))
	case pnChat != nil && pnChat["lid"] == nil:
		_, err = t.q.Run(t.ctx, "UPDATE chats SET lid = ? WHERE id = ?", lid, db.Int(pnChat, "id"))
	}
	if err != nil {
		return err
	}
	return t.foldContacts(lid, pn)
}

// foldContacts keeps one contact row per person: the LID row's names move
// onto the phone row.
func (t *tx) foldContacts(lid, pn string) error {
	lidRow, err := t.q.Get(t.ctx, "SELECT * FROM contacts WHERE account_id = ? AND jid = ?", t.s.account, jid.LID(lid))
	if err != nil {
		return err
	}
	pnRow, err := t.q.Get(t.ctx, "SELECT 1 FROM contacts WHERE account_id = ? AND jid = ?", t.s.account, jid.PN(pn))
	if err != nil {
		return err
	}
	switch {
	case lidRow != nil && pnRow != nil:
		if _, err := t.q.Run(t.ctx,
			`UPDATE contacts SET lid = ?, profile_name = coalesce(profile_name, ?), saved_name = coalesce(saved_name, ?),
           verified_name = coalesce(verified_name, ?), first_seen_at = min(first_seen_at, ?)
         WHERE account_id = ? AND jid = ?`,
			lid, lidRow["profile_name"], lidRow["saved_name"], lidRow["verified_name"], lidRow["first_seen_at"], t.s.account, jid.PN(pn)); err != nil {
			return err
		}
		_, err = t.q.Run(t.ctx, "DELETE FROM contacts WHERE account_id = ? AND jid = ?", t.s.account, jid.LID(lid))
	case lidRow != nil:
		_, err = t.q.Run(t.ctx, "UPDATE contacts SET jid = ?, wa_id = ? WHERE account_id = ? AND jid = ?", jid.PN(pn), pn, t.s.account, jid.LID(lid))
	case pnRow != nil:
		_, err = t.q.Run(t.ctx, "UPDATE contacts SET lid = coalesce(lid, ?) WHERE account_id = ? AND jid = ?", lid, t.s.account, jid.PN(pn))
	}
	return err
}

func (t *tx) mergeChats(from, into db.Row, lid string) error {
	fromID, intoID := db.Int(from, "id"), db.Int(into, "id")
	stmts := []struct {
		sql  string
		args []any
	}{
		{"UPDATE messages SET chat_id = ? WHERE chat_id = ?", []any{intoID, fromID}},
		{"UPDATE chat_events SET chat_id = ? WHERE chat_id = ?", []any{intoID, fromID}},
		// Node left external_refs behind, which the delete below can't do with
		// foreign keys on. A ref both chats carry stays once, on the phone chat.
		{"UPDATE OR IGNORE external_refs SET chat_id = ? WHERE chat_id = ?", []any{intoID, fromID}},
		{"DELETE FROM external_refs WHERE chat_id = ?", []any{fromID}},
	}
	for _, st := range stmts {
		if _, err := t.q.Run(t.ctx, st.sql, st.args...); err != nil {
			return err
		}
	}
	fromNewer := db.Int(from, "state_at") > db.Int(into, "state_at")
	pick := into
	if fromNewer {
		pick = from
	}
	if _, err := t.q.Run(t.ctx,
		`UPDATE chats SET lid = ?, created_at = min(created_at, ?), title = coalesce(title, ?),
         state = ?, state_at = ?, snoozed_until = ?,
         avatar_key = coalesce(avatar_key, (SELECT avatar_key FROM chats WHERE id = ?)),
         avatar_at = coalesce(avatar_at, (SELECT avatar_at FROM chats WHERE id = ?))
       WHERE id = ?`,
		lid, from["created_at"], from["title"], pick["state"], pick["state_at"], pick["snoozed_until"], fromID, fromID, intoID); err != nil {
		return err
	}
	if _, err := t.q.Run(t.ctx, "DELETE FROM chats WHERE id = ?", fromID); err != nil {
		return err
	}
	delete(t.touched, fromID)
	t.touched[intoID] = true
	return nil
}

func (t *tx) setGroupTitle(groupJID, title string, now *int64) error {
	if !t.s.groups {
		return nil
	}
	found, err := t.chatBy("jid", groupJID)
	if err != nil {
		return err
	}
	if found != nil {
		_, err = t.q.Run(t.ctx, "UPDATE chats SET title = ? WHERE id = ?", title, db.Int(found, "id"))
	} else if now != nil {
		_, err = t.q.Run(t.ctx, "INSERT INTO chats (account_id, kind, jid, title, created_at) VALUES (?, 'group', ?, ?, ?)", t.s.account, groupJID, title, *now)
	}
	return err
}

// RefreshChat derives one chat's summary and reply state again, on its own.
func (s *Store) RefreshChat(ctx context.Context, chatID int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.inTx(ctx, func(t *tx) error { return t.refresh(chatID) })
	return err
}

// refresh derives the chat's summary and reply state from its messages.
// Called once per touched chat at the end of each transaction, so a history
// chunk costs one pass per chat, not per message.
func (t *tx) refresh(chatID int64) error {
	chat, err := t.q.Get(t.ctx, "SELECT * FROM chats WHERE id = ?", chatID)
	if err != nil || chat == nil {
		return err
	}
	last, err := t.q.Get(t.ctx, "SELECT id, sent_at, direction FROM messages WHERE chat_id = ? AND type != 'reaction' ORDER BY sent_at DESC, id DESC LIMIT 1", chatID)
	if err != nil {
		return err
	}
	lastIn, err := t.q.Get(t.ctx, "SELECT max(sent_at) AS t FROM messages WHERE chat_id = ? AND direction = 'in' AND type NOT IN ('reaction', 'system')", chatID)
	if err != nil {
		return err
	}
	lastOut, err := t.q.Get(t.ctx, "SELECT max(sent_at) AS t FROM messages WHERE chat_id = ? AND direction = 'out' AND type != 'system'", chatID)
	if err != nil {
		return err
	}
	after := int64(-1)
	if p := db.IntP(lastOut, "t"); p != nil {
		after = *p
	}
	pending, err := t.q.Get(t.ctx,
		`SELECT min(sent_at) AS first, max(sent_at) AS last, count(*) AS n FROM messages
       WHERE chat_id = ? AND direction = 'in' AND type NOT IN ('reaction', 'system') AND revoked_at IS NULL AND sent_at > ?`,
		chatID, after)
	if err != nil {
		return err
	}
	reply := Derive(Inputs{
		Kind:    db.Str(chat, "kind"),
		State:   db.Str(chat, "state"),
		StateAt: db.IntP(chat, "state_at"),
		Pending: Pending{First: db.IntP(pending, "first"), Last: db.IntP(pending, "last"), Count: db.Int(pending, "n")},
	})
	_, err = t.q.Run(t.ctx,
		`UPDATE chats SET last_message_at = ?, last_message_id = ?, last_direction = ?, last_inbound_at = ?,
         last_outbound_at = ?, awaiting_since = ?, needs_reply = ?, unanswered_count = ?, state = ?,
         state_at = CASE WHEN state != ? THEN ? ELSE state_at END
       WHERE id = ?`,
		db.IntP(last, "sent_at"), db.IntP(last, "id"), db.StrP(last, "direction"), db.IntP(lastIn, "t"),
		db.IntP(lastOut, "t"), reply.AwaitingSince, reply.NeedsReply, reply.UnansweredCount, reply.State,
		reply.State, db.IntP(pending, "last"),
		chatID)
	return err
}

/* ------------------------------------------------------------------ contacts */

func (t *tx) rememberSender(m *normalize.Message, now int64) error {
	if m.FromMe {
		return nil
	}
	pn, lid := m.SenderPN, m.SenderLID
	if pn != "" && lid != "" && m.Chat.Kind == "group" {
		if err := t.learn(lid, pn, now); err != nil {
			return err
		}
	}
	if pn == "" && lid == "" {
		return nil
	}
	return t.upsertContact(pn, lid, names{profile: m.SenderName}, now)
}

// applyContact is one contact from the phone's address book: its name is the
// saved name.
func (t *tx) applyContact(c event.Contact, now int64) error {
	var pn, lid string
	for _, j := range []string{c.JID, c.LID, c.PN} {
		p := jid.Person(j)
		if p == "" {
			continue
		}
		if jid.Kind(p) == jid.KindPN {
			if pn == "" {
				pn = jid.Digits(p)
			}
		} else if lid == "" {
			lid = jid.Digits(p)
		}
	}
	if pn == "" && lid == "" {
		return nil
	}
	if pn != "" && lid != "" {
		if err := t.learn(lid, pn, now); err != nil {
			return err
		}
	}
	return t.upsertContact(pn, lid, names{saved: strP(c.FullName)}, now)
}

type names struct{ profile, saved, verified *string }

func strP(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func (t *tx) upsertContact(pn, lid string, n names, now int64) error {
	var err error
	if pn == "" && lid != "" {
		if pn, err = t.pnForLID(lid); err != nil {
			return err
		}
	}
	if lid == "" && pn != "" {
		if lid, err = t.lidForPN(pn); err != nil {
			return err
		}
	}
	j := jid.LID(lid)
	if pn != "" {
		j = jid.PN(pn)
	}
	_, err = t.q.Run(t.ctx,
		`INSERT INTO contacts (account_id, jid, wa_id, lid, profile_name, saved_name, verified_name, first_seen_at, last_seen_at)
       VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
       ON CONFLICT (account_id, jid) DO UPDATE SET
         wa_id = coalesce(excluded.wa_id, wa_id),
         lid = coalesce(excluded.lid, lid),
         profile_name = coalesce(excluded.profile_name, profile_name),
         saved_name = coalesce(excluded.saved_name, saved_name),
         verified_name = coalesce(excluded.verified_name, verified_name),
         last_seen_at = max(last_seen_at, excluded.last_seen_at)`,
		t.s.account, j, nullable(pn), nullable(lid), n.profile, n.saved, n.verified, now, now)
	return err
}

/* ------------------------------------------------------------------- history */

// historyFirst applies what a blob carries besides its messages, before
// them: the LID pairs, so its messages resolve to the right chats, then the
// push names and the chat titles. A bootstrap blob can carry thousands of
// each, and each pair takes several statements, so they go in transactions of
// TxMessages items: one transaction for all of them outlives Lumbung's 60 s
// transaction limit and is rolled back. Every step is an upsert, so a stop
// partway through and a replay apply them again harmlessly.
func (s *Store) historyFirst(ctx context.Context, h *waHistorySync.HistorySync, now int64, res *Result) error {
	var steps []func(t *tx) error
	for _, m := range h.GetPhoneNumberToLidMappings() {
		steps = append(steps, func(t *tx) error { return t.learnFrom(m.GetLidJID(), m.GetPnJID(), now) })
	}
	for _, p := range h.GetPushnames() {
		steps = append(steps, func(t *tx) error {
			return t.applyName(event.KindPushName, event.Name{JID: p.GetID(), Name: p.GetPushname()}, now)
		})
	}
	for _, c := range h.GetConversations() {
		if c.GetName() != "" || c.GetDisplayName() != "" {
			steps = append(steps, func(t *tx) error { return t.applyTitles([]*waHistorySync.Conversation{c}) })
		}
	}
	for i := 0; i < len(steps); i += TxMessages {
		chunk := steps[i:min(i+TxMessages, len(steps))]
		out, err := s.inTx(ctx, func(t *tx) error {
			for _, step := range chunk {
				if err := step(t); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
		res.add(out)
	}
	return nil
}

// historyProgress counts the chunk's messages. Only the syncs that report
// the account's progress move history_sync; an on-demand answer (the
// backfill) carries none and leaves it alone.
func (t *tx) historyProgress(h *waHistorySync.HistorySync, part, parts, count int, now int64) error {
	switch h.GetSyncType() {
	case waHistorySync.HistorySync_INITIAL_BOOTSTRAP, waHistorySync.HistorySync_RECENT, waHistorySync.HistorySync_FULL:
		state := "running"
		if h.GetProgress() >= 100 {
			state = "done"
		}
		_, err := t.q.Run(t.ctx, "UPDATE accounts SET history_messages = history_messages + ?, history_sync = ?, history_sync_at = ? WHERE id = ?",
			count, state, now, t.s.account)
		return err
	}
	_, err := t.q.Run(t.ctx, "UPDATE accounts SET history_messages = history_messages + ? WHERE id = ?", count, t.s.account)
	return err
}
