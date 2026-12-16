// Package replay rebuilds an inbox from raw_events: after a normalizer fix,
// or to check that a restored snapshot still replays. Ported from
// src/ingest/replay.ts.
//
// The target gets every wm.* raw event again, in order, with its original
// received_at. Rows the Baileys ingest wrote can't be read by the Go one and
// are skipped and counted (ADR 0007). Triage state (done, snoozed, notes) is
// people's work and isn't in raw_events, so a rebuilt inbox starts with every
// chat open.
package replay

import (
	"context"

	"github.com/zakiego/wa-hub/internal/db"
	"github.com/zakiego/wa-hub/internal/event"
	"github.com/zakiego/wa-hub/internal/store"
)

// All replays every raw event of source into target. applied counts the
// events stored again, skipped the ones of a kind the Go ingest never wrote.
func All(ctx context.Context, source, target db.DB) (applied, skipped int, err error) {
	s := store.New(target, true, "all")
	var after int64
	// One row per request: a history payload can be megabytes, and Lumbung
	// caps what one request returns.
	for {
		row, err := source.Get(ctx, "SELECT id, kind, received_at, payload FROM raw_events WHERE id > ? ORDER BY id LIMIT 1", after)
		if err != nil {
			return applied, skipped, err
		}
		if row == nil {
			return applied, skipped, nil
		}
		after = db.Int(row, "id")
		kind := db.Str(row, "kind")
		if !event.IsHandled(kind) {
			skipped++
			continue
		}
		if _, err := s.Ingest(ctx, kind, []byte(db.Str(row, "payload")), db.Int(row, "received_at")); err != nil {
			return applied, skipped, err
		}
		applied++
	}
}
