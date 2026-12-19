# wa-hub plan

wa-hub pulls WhatsApp data from several accounts, stores it, and serves it to other apps
over REST and MCP, plus a dashboard to read it. It reads only. It never sends a message.

It starts as a lift of `apps/vorneo/wa-inbox` from `zakiego/kalimantan-sites-group`
(root checkout `~/Code/JS/astro/2026/kalimantan-sites-group`). That code is the reference
for everything below: read its `README.md`, `src/`, `test/`, and
`docs/design/vorneo-whatsapp-ingest.md` (round 4 decisions) before writing code.

Accounts on day one:

| id | What | Pairing |
|---|---|---|
| `vorneo` | Vorneo's business number, live today in `vorneo-wa` | Reuse the existing `wa-auth` volume, no re-pair |
| `personal` | Zaki's personal number | New pairing code, needs Zaki's phone |

Update (2026-12-19): ADR 0012 superseded the per-container layout below. Accounts are rows in `hub.db`, and one `ingest` container runs a process per account, each pairing at `/data/<id>/whatsmeow.db`. The text below is kept as the history of how it was planned.

## Shape

```
WhatsApp (linked device per account)
   │
ingest-<account>   one container per account, same image, ACCOUNT_ID env
   │  Baileys, read-only; auth in volume wa-hub_<account>
   ▼
Lumbung: database wa-<account> + bucket wa-<account>   (vorneo keeps vorneo-wa, see ADR 0002)
   ▲
app (Hono, one container)
   ├─ /v1/accounts/:account/...   REST, bearer token scoped to accounts
   ├─ /mcp                        MCP streamable HTTP, same tokens
   ├─ /app                        dashboard (Vite + React + ui-sdk), behind Cloudflare Access
   └─ /livez, /health
   ▲
wa-hub.zakiego.com through the mac-mini-m4-opencode tunnel (zaki-selfhost)
```

## Decisions (ADRs in docs/adr/)

1. 0001 Repo and stack: private `zakiego/wa-hub`, Node 24, Hono, Baileys, `@libsql/client`, pnpm. Superseded for the backend by 0007 (Go, whatsmeow). Plain TypeScript run by Node as wa-inbox does. No monorepo tooling unless the dashboard build needs a second package.
2. 0002 One Lumbung database and bucket per account. A token, a backup and a wipe each touch one account. `raw_events` has no `account_id`, and this makes that a non-issue. The vorneo account keeps database and bucket `vorneo-wa`, so cutover moves no rows. Account config maps id to database and bucket names.
3. 0003 One ingest container per account. A crash, a logout or a 440 on one number never touches the other. Adding an account is a config line plus `compose.yaml` regenerated from it with `wa-hub compose`, not code.
4. 0004 Auth. wa-hub issues its own tokens (hashed at rest in a small `meta` database, or a file to start), each scoped to a list of accounts and `read` only. vorneo's Worker gets a token for `vorneo` only. Personal data is never reachable with a vorneo token. `/app` sits behind a Cloudflare Access app (Zaki's email). `/v1` and `/mcp` bypass Access and check the bearer. OAuth for claude.ai web connectors is a later phase (see `mcp-oauth-claude-web` skill).
5. 0005 Per-account policy in config: timezone, business hours, quiet window, media download (`all`, `on-demand`, `none`), group ingest on or off, transcription language. Defaults copy vorneo's current values. `personal` starts with media `on-demand` and groups on, because a personal number has far more group traffic and media.
6. 0006 Generic only. Drop `vorneo_deal_ref`, `assignee` and `x-vorneo-actor` from wa-hub's API. Replace them with `x-actor` and a generic `external_refs` (chat id, system, ref, url) table that clients like vorneo can write later. Keep triage state (open, snoozed, done), notes and FTS search. The existing columns stay in the vorneo database untouched, the API just stops exposing them.

## Phases

Each phase ends with tests green and an atomic Conventional Commit per logical change.

1. Scaffold. `git init -b main`, create the private GitHub repo `zakiego/wa-hub`, write the ADRs, copy wa-inbox's `src/`, `test/`, `Dockerfile`, `compose.yaml`, lockfile with history noted in the first commit message (source commit `d399b6da`). Tests pass unchanged.
2. Multi-account core. Replace `ACCOUNT_ID = "vorneo"` with an account registry loaded from config. Every query takes the account. Per-account policy (ADR 0005). Database and bucket per account (ADR 0002). Tests: two accounts in one test run never see each other's rows.
3. API v1. Routes move under `/v1/accounts/:account/` (chats, chat, state, notes, search, stats, status, media) plus `GET /v1/accounts`. Token scopes (ADR 0004). Tests: a token for `vorneo` gets 403 on `personal`.
4. MCP. `/mcp` with read-only tools: `list_accounts`, `list_chats`, `get_chat`, `search_messages`, `get_media`, `get_stats`. Every tool takes `account`. Results capped like Lumbung's (rows and bytes) with a note when cut. Port the media handling from vorneo's `src/server/waInboxRead.ts` (images inline, audio and documents as text when a transcriber is configured).
5. Dashboard. Run the `zaki-design-ui` pipeline in Build mode. Reference: vorneo's current inbox (`apps/vorneo/src/pages/admin/whatsapp/inbox/`, islands in `src/components/react/admin/waInbox/`), so the brief counts as clear. New project, so it's ui-sdk, not shadcn. Screens: account switcher, chat list (tabs unanswered, all, snoozed), thread with media inline, search, notes and triage, stats, status and pairing state. Served by the app at `/app`.
5a. Go backend (ADR 0007, added 2026-11-18). Port everything server-side to Go: core (registry, policy, zones, schema and migrations, SQLite and Lumbung access, object store), then the HTTP surface (REST, tokens, Access, MCP, `/app` files) with the Node tests ported as the spec, then the ingest on whatsmeow with the same socket rules, pace and background loops. Delete the Node backend when the Go port passes. Done 2026-11-18 on branch `feat/go-backend`: `cmd/wa-hub` (with `wa-hub compose` and `wa-hub token`) and `cmd/wa-hub-ingest`; the Node backend is deleted on the same branch.
6. Selfhost. `zaki-selfhost` New app steps: port from `free-port.sh`, healthcheck `/livez`, Docker secrets in `~/.secrets/wa-hub/`, deploy checkout `~/selfhost/wa-hub`, hostname `wa-hub.zakiego.com`, Access app on `/app`, m4-alerts health URL, gated auto-deploy (paths, quiet hours 23 to 6 WITA, 30 min gap) like vorneo-wa today.
7. Cutover of `vorneo` (needs Zaki's go and the Vorneo phone, ADR 0007). In a quiet window: stop `vorneo-wa` ingest and unlink its device on the phone, start wa-hub's `ingest-vorneo` on the same `vorneo-wa` database, pair it with a pairing code, check new messages land and the backfill starts. Keep `vorneo-wa` containers stopped (not removed) for 7 days as rollback. Then remove its row from `webhook/apps.json` and the Apps table.
8. Pair `personal` (needs Zaki's phone). Start `ingest-personal`, read the pairing code from its log, Zaki enters it, history sync runs at the paced rate.
9. Vorneo follow-up in kalimantan-sites-group (its own PR there, `feat(vorneo/admin): ...`): point `WA_API_URL` at wa-hub, mint a `vorneo`-only token, switch the 4 MCP tools and the proxy routes to `/v1/accounts/vorneo/...`, replace the admin inbox pages with a link to `https://wa-hub.zakiego.com/app`, move `infra/d1-guard`'s `waHealth.mjs` to the new health URL, then delete `apps/vorneo/wa-inbox` and update `apps/vorneo/docs/reference/wa-inbox.md`. Cross-app: none (kebunsawit has no WA reads).

## Not in scope

Sending messages, replying, or any write to WhatsApp (since added, text only: ADR 0009). Contact sync to other apps. OAuth for claude.ai web (later phase). A shared component package with vorneo.

## Risks

- Disk: the mini had 7.4 GB free on 2026-11-18, and `deploy.sh` refuses under 5 GB. Check before every install and build. A second image set plus the personal media bucket will grow.
- WhatsApp linked-device limit is 4 per number. `personal` already has utusan linked (guess: utusan uses the personal number, check `~/.utusan` before pairing).
- Personal history sync can be large. Pace it with the existing `pace.ts` and keep media `on-demand` until volume is known.
- A deploy reconnects every socket. Keep the gated auto-deploy.
- Rolling back after a migration on `vorneo-wa` is unsafe. `scripts/pre-deploy.sh` takes a Lumbung snapshot of every account database first, as recall backs up.
