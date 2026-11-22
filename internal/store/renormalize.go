package store

import (
	"context"
	"fmt"

	"github.com/zakiego/wa-hub/internal/db"
	"github.com/zakiego/wa-hub/internal/event"
	"github.com/zakiego/wa-hub/internal/normalize"
)

// Renormalized is one unsupported row the current normalizer reads as
// something else.
type Renormalized struct {
	MessageID   int64
	WaMessageID string
	Type        string // the type it has now
	Media       bool   // a media row was added for it
}

// RenormalizeResult is what RenormalizeUnsupported found.
type RenormalizeResult struct {
	// Checked is every unsupported row whose raw event the Go ingest wrote.
	Checked int
	// Changed are the rows that read as something else now. With apply
	// false they are what would change.
	Changed []Renormalized
	// Queued are the media ids added as pending, for the download queue.
	Queued []int64
}

// RenormalizeUnsupported reads every unsupported message again from the raw
// event it came from, with the current normalizer, and when it now reads as a
// known type, sets that type and body and adds its media row. It's for rows
// stored before a normalizer fix: inserts are ON CONFLICT DO NOTHING, so
// ingesting the event again changes nothing.
//
// Only the type, body and a missing quote change. The row keeps its id,
// triage state and everything else. Rows from the Baileys ingest have no
// wm.* raw event and are left alone. With apply false nothing is written.
func (s *Store) RenormalizeUnsupported(ctx context.Context, apply bool) (RenormalizeResult, error) {
	var res RenormalizeResult
	rows, err := s.db.All(ctx,
		`SELECT m.id, m.wa_message_id, m.raw_event_id FROM messages m JOIN raw_events r ON r.id = m.raw_event_id
       WHERE m.account_id = ? AND m.type = 'unsupported' AND r.kind IN (?, ?)
       ORDER BY m.raw_event_id, m.id`,
		s.account, event.KindMessage, event.KindHistory)
	if err != nil {
		return res, err
	}
	res.Checked = len(rows)
	byEvent := map[int64]map[string]int64{}
	var order []int64
	for _, r := range rows {
		ev := db.Int(r, "raw_event_id")
		if byEvent[ev] == nil {
			byEvent[ev] = map[string]int64{}
			order = append(order, ev)
		}
		byEvent[ev][db.Str(r, "wa_message_id")] = db.Int(r, "id")
	}
	for _, ev := range order {
		// One event per request: a history payload can be megabytes.
		raw, err := s.db.Get(ctx, "SELECT kind, received_at, payload FROM raw_events WHERE id = ?", ev)
		if err != nil {
			return res, err
		}
		outs, err := outsOf(db.Str(raw, "kind"), []byte(db.Str(raw, "payload")), db.Int(raw, "received_at"))
		if err != nil {
			return res, fmt.Errorf("raw event %d: %w", ev, err)
		}
		want := byEvent[ev]
		var found []*normalize.Message
		for _, o := range outs {
			if o.Kind != normalize.KindMessage || o.Message.Type == "unsupported" {
				continue
			}
			if _, ok := want[o.Message.WaMessageID]; ok {
				found = append(found, o.Message)
				delete(want, o.Message.WaMessageID) // once, if an event repeats it
			}
		}
		if len(found) == 0 {
			continue
		}
		if !apply {
			for _, m := range found {
				res.Changed = append(res.Changed, Renormalized{MessageID: byEvent[ev][m.WaMessageID], WaMessageID: m.WaMessageID, Type: m.Type, Media: m.Media != nil})
			}
			continue
		}
		for i := 0; i < len(found); i += TxMessages {
			changed, queued, err := s.renormalize(ctx, found[i:min(i+TxMessages, len(found))])
			if err != nil {
				return res, err
			}
			res.Changed = append(res.Changed, changed...)
			res.Queued = append(res.Queued, queued...)
		}
	}
	return res, nil
}

// renormalize writes one transaction's worth of found messages.
func (s *Store) renormalize(ctx context.Context, found []*normalize.Message) (changed []Renormalized, queued []int64, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err = s.inTx(ctx, func(t *tx) error {
		// A retried transaction starts again from here.
		changed, queued = nil, nil
		for _, m := range found {
			row, err := t.q.Get(t.ctx,
				`UPDATE messages SET type = ?, body = ?, quoted_wa_message_id = coalesce(quoted_wa_message_id, ?)
           WHERE account_id = ? AND wa_message_id = ? AND type = 'unsupported' RETURNING id, chat_id`,
				m.Type, m.Body, m.Quoted, t.s.account, m.WaMessageID)
			if err != nil {
				return err
			}
			if row == nil {
				continue // changed since it was read
			}
			id := db.Int(row, "id")
			t.touched[db.Int(row, "chat_id")] = true
			if m.Media != nil {
				mediaID, err := t.insertMedia(id, m.Media, "history")
				if err != nil {
					return err
				}
				if mediaID != nil {
					queued = append(queued, *mediaID)
				}
			}
			changed = append(changed, Renormalized{MessageID: id, WaMessageID: m.WaMessageID, Type: m.Type, Media: m.Media != nil})
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return changed, queued, nil
}
