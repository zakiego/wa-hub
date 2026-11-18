# 0007: Go backend, whatsmeow ingest

Date: 2026-11-18. Status: accepted. Supersedes 0001 for the backend.

## Context

Phases 1 to 4 lifted wa-inbox as Node (Baileys, Hono, `@libsql/client`, MCP SDK v2). Zaki asked for the backend in Go and the frontend in JS, as a full rewrite rather than a split stack. The only Go WhatsApp library that is maintained and multi-device is whatsmeow (`go.mau.fi/whatsmeow`). Baileys' auth folder (`wa-auth/`) and whatsmeow's device store are different formats, so the live vorneo pairing doesn't carry over.

## Decision

Everything server-side is Go; the dashboard stays Vite + React + ui-sdk under `web/`.

- Go 1.27.4 in `go.mod` (go.dev's current release on 2026-11-18). Two binaries, so an app-only deploy never rebuilds or restarts a WhatsApp socket: `cmd/wa-hub-ingest` (one account per process, ADR 0003) and `cmd/wa-hub` (REST, MCP, dashboard files, and the `token`, `replay` and `compose` subcommands).
- whatsmeow for the socket. Its device store is SQLite in the account's volume (`/data/whatsmeow.db`), never in Lumbung. Same rules as wa-inbox: read-only toward people, pairing code, park on 401/403/440/463, backoff, the shared pace (40 to 100 s gaps, breaks, 40 an hour, 400 a day, quiet hours), history backfill on demand, profile photos in the preview size, media re-upload requests to the account's own phone. A test fails if a send call appears outside the allowed list.
- The archive schema, the migrations and every row stay as they are, so the Go code reads `vorneo-wa` as it is. Lumbung is reached over libSQL's HTTP protocol; local dev and tests use a SQLite file (`modernc.org/sqlite`, pure Go, FTS5).
- `raw_events` from Go are whatsmeow events as protojson, with kinds prefixed `wm.`. Rows Baileys wrote stay and can't be replayed by the Go code; replay skips kinds it doesn't know.
- The HTTP surface (routes, JSON shapes, status codes, tokens, Access) is the one phases 3 and 4 defined. The Node tests are the spec, ported to Go. `net/http` routing, the official MCP Go SDK.
- The Node backend is deleted once the Go port passes the same tests. `package.json` stays for `web/` only.

## Consequences

The vorneo cutover (plan phase 7) is a re-pair, not a volume copy: it needs Zaki's phone, and Baileys' `vorneo-wa` ingest has to stop first so the number never has two of our devices linked at once (the limit is 4). History older than what the phone sends on pairing comes back through the paced backfill, and rows already in `vorneo-wa` stay; messages dedupe on `(account_id, wa_message_id)`.

Go builds are reproducible with `-trimpath`, so an unchanged ingest binary gives an unchanged image layer. Node 24 and pnpm stay in the toolchain only to build the dashboard.
