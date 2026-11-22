package queries

import (
	"context"

	"github.com/zakiego/wa-hub/internal/db"
)

// ChangeRow is one message for the changes feed (GET /api/v1/changes),
// with the chat and sender names already resolved.
type ChangeRow struct {
	ID          int64
	WaMessageID string
	Direction   string
	SenderJid   *string
	SenderName  *string
	Type        string
	Body        *string
	SentAt      int64
	ReceivedAt  int64
	Edited      bool
	Chat        ChatItem
	MediaKind   *string
	VoiceNote   bool
	Filename    *string
}

// MaxMessageID is the newest message id in the account's database, 0 when
// it has none.
func MaxMessageID(ctx context.Context, q db.Sql) (int64, error) {
	r, err := q.Get(ctx, "SELECT coalesce(max(id), 0) AS id FROM messages")
	if err != nil || r == nil {
		return 0, err
	}
	return db.Int(r, "id"), nil
}

// Changes is up to limit messages with after < id <= upTo and sent_at >=
// since, in id order (insertion order). Reactions, system rows, unsupported
// rows and deleted messages are left out: they say nothing worth keeping.
func Changes(ctx context.Context, q db.Sql, after, upTo, since int64, limit int) ([]ChangeRow, error) {
	rows, err := q.All(ctx, `SELECT m.id AS m_id, m.wa_message_id, m.direction, m.sender_jid, m.sender_name,
       sc.saved_name AS sender_saved_name, m.type AS m_type, m.body, m.sent_at, m.received_at, m.edited_at,
       c.id AS c_id, c.kind AS c_kind, c.jid AS c_jid, c.wa_id AS c_wa_id, c.lid AS c_lid, c.title AS c_title, `+nameColumns+`,
       md.kind AS md_kind, md.voice_note AS md_voice_note, md.filename AS md_filename
     FROM messages m
     JOIN chats c ON c.id = m.chat_id
     LEFT JOIN contacts sc ON sc.account_id = m.account_id AND sc.jid = m.sender_jid
     LEFT JOIN media md ON md.message_id = m.id
     WHERE m.id > ? AND m.id <= ? AND m.sent_at >= ?
       AND m.type NOT IN ('reaction', 'system', 'unsupported') AND m.revoked_at IS NULL
     ORDER BY m.id LIMIT ?`, after, upTo, since, limit)
	if err != nil {
		return nil, err
	}
	out := make([]ChangeRow, len(rows))
	for i, r := range rows {
		kind, jid := str(r["c_kind"]), str(r["c_jid"])
		c := ChangeRow{
			ID:          db.Int(r, "m_id"),
			WaMessageID: str(r["wa_message_id"]),
			Direction:   str(r["direction"]),
			SenderJid:   strP(r, "sender_jid"),
			SenderName:  strP(r, "sender_saved_name"),
			Type:        str(r["m_type"]),
			Body:        strP(r, "body"),
			SentAt:      db.Int(r, "sent_at"),
			ReceivedAt:  db.Int(r, "received_at"),
			Edited:      db.IntP(r, "edited_at") != nil,
			Chat: ChatItem{
				ID: db.Int(r, "c_id"), Kind: &kind, Jid: jid,
				WaID: strP(r, "c_wa_id"), Lid: strP(r, "c_lid"), Title: strP(r, "c_title"),
				SavedName: strP(r, "saved_name"), ProfileName: strP(r, "profile_name"),
			},
			MediaKind: strP(r, "md_kind"),
			VoiceNote: one(r, "md_voice_note"),
			Filename:  strP(r, "md_filename"),
		}
		if c.SenderName == nil {
			c.SenderName = strP(r, "sender_name")
		}
		out[i] = c
	}
	return out, nil
}
