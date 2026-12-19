# 0003: One ingest container per account

Date: 2026-11-18. Status: accepted.

## Context

A Baileys socket can crash, get logged out, get replaced (440) or get restricted. Each of these should stay with the number it happened to. A deploy that touches ingest code reconnects every socket it restarts.

## Decision

One ingest container per account, all from the same image, picked by `ACCOUNT_ID`. Each has its own auth volume, `wa-hub_<account>`. The app (REST, MCP, dashboard) is one container that reads every account.

Adding an account is a line in `accounts.json` plus a regenerated `compose.yaml` (`node scripts/compose.ts`), not code.

## Consequences

A park or crash on one number never touches the other. Each socket has its own pace (`pace.ts`), so one account's backfill never spends the other's budget. One more container per account costs about 100 MB of memory each.

Update (2026-11-18): the generator is `wa-hub compose` (`internal/composegen`), not `scripts/compose.ts`.

Update (2026-12-16): an account can also be added from the dashboard. Those run as one process each under a single `ingest-added` container (0010).

Update (2026-12-19): superseded by 0012. One `ingest` container runs a process per account, read from `hub.db`, and `accounts.json`, `wa-hub compose` and the generated `compose.yaml` are gone.
