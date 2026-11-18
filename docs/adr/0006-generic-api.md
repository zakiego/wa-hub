# 0006: Generic API, no client fields

Date: 2026-11-18. Status: accepted.

## Context

wa-inbox's API exposes `vorneo_deal_ref`, `assignee` and requires `x-vorneo-actor` on writes. Those belong to one client.

## Decision

wa-hub's API drops `dealRef` and `assignee`, and reads the actor from `x-actor`. A generic `external_refs` table (chat id, system, ref, url) lets a client like vorneo attach its own references later. Triage state (open, snoozed, done), notes and FTS search stay.

The existing columns stay in the `vorneo-wa` database untouched: no migration drops them, the API just stops reading them.

## Consequences

vorneo switches its header to `x-actor` in its follow-up PR (plan phase 9). No data moves. A future migration can drop the old columns once nothing reads them.
