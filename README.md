# wa-hub

wa-hub archives WhatsApp chats from several accounts and serves them to other apps over
REST and MCP, plus a dashboard to read and answer them. It reads everything and writes one
thing: a text message a person asked it to send (ADR 0009). An account sends only when its
policy says so, and a key or connection only when a person gave it the `send` scope.

The dashboard's reply advisor drafts replies in the owner's voice, learned from what they
sent before, and can read other MCP servers for context. It never sends: the owner picks a
draft, edits it and sends it.

The backend is Go (ADR 0007): one ingest process per account on
[whatsmeow](https://github.com/tulir/whatsmeow), and one app process for REST, MCP and the
dashboard files. The dashboard is Vite, React and ui-sdk under `web/`. Storage is Lumbung,
one database and one bucket per account. Plan and decisions: `docs/plan.md`,
`docs/adr/`. Deploying and the runbooks: [`docs/deploy.md`](docs/deploy.md).

```
WhatsApp (one linked device per account, "Chrome (Mac OS)")
   │
ingest-<account>   one container per account, same image, ACCOUNT_ID env
   │  whatsmeow; reads all, sends queued texts; device store in volume wa-hub_<account>
   ▼
Lumbung: database + bucket per account (vorneo keeps vorneo-wa, ADR 0002)
   ▲
app (one container)
   ├─ /v1/accounts/:account/...   REST, bearer token scoped to accounts
   ├─ /api/v1/changes             the changes feed Recall pulls, same tokens
   ├─ /mcp                        MCP streamable HTTP, same tokens or OAuth (ADR 0008)
   ├─ /.well-known, /oauth        OAuth discovery, registration and tokens for MCP clients
   ├─ /app                        dashboard, behind Cloudflare Access
   │    └─ reply advisor ──► model gateway (Simpang), and the MCP servers added in Koneksi
   └─ /livez, /health
   ▲
wa-hub.zakiego.com through the mac-mini-m4-opencode tunnel (zaki-selfhost)
```

## Layout

```
cmd/wa-hub/            serve (default), token, replay, compose, seed, healthcheck
cmd/wa-hub-ingest/     one account per process
internal/accounts      the registry (accounts.json) and per-account policy
internal/db            SQLite file and Lumbung over libSQL HTTP; schema in internal/schema
internal/objects       object store: Lumbung buckets, or local files in dev
internal/event         the wm.* events stored raw
internal/normalize     events to rows
internal/store         the archive writer
internal/replay        rebuild an archive from raw_events
internal/httpapi       REST and the dashboard files; tokens, access, queries, stats beside it
internal/mcpserver     MCP tools; internal/reader reads media for them (Workers AI)
internal/outbox        texts on their way out: the app queues, the ingest sends
internal/advisor       the reply advisor: drafts, learned style, MCP client
internal/hubdb         the app's own database: API keys, MCP servers, advisor state
internal/oauth         OAuth 2.1 for /mcp: discovery, registration, consent page, tokens
internal/ingest        pace, backoff, lifecycle, media, backfill, photos, re-upload
internal/ingest/wasocket   the only package that imports whatsmeow's client
internal/guard         tests that keep every WhatsApp write but the one text send out
internal/composegen    compose.yaml from accounts.json
internal/seed          the demo inbox
web/                   the dashboard
```

## Env

Every variable is optional except `ACCOUNT_ID` for the ingest.

| Variable | Process | What |
|---|---|---|
| `WA_HUB_ACCOUNTS` | both | the registry file, default `./accounts.json` |
| `ACCOUNT_ID` | ingest | which account this process holds |
| `LUMBUNG_URL` | both | the engine's base URL. Unset: local files under `DATA_DIR/<account>/` (`inbox.db`, `media-store/`) |
| `LUMBUNG_TOKEN_<ID>` | both | an account's Lumbung token, else the Docker secret `/run/secrets/lumbung-token-<id>` |
| `LUMBUNG_MAX_RPS` | both | requests a second each process sends Lumbung |
| `DATA_DIR` | both | default `/data`. The ingest keeps `whatsmeow.db` (the pairing) here, the app `oauth.db` and `hub.db` (API keys, MCP servers, advisor state) |
| `WA_PAIR_NUMBER` | ingest | digits, only while pairing. compose fills it from `WA_PAIR_NUMBER_<ID>` in the shell. The fallback: the dashboard's Status page pairs without it ([deploy.md](docs/deploy.md), step 5) |
| `WA_PAIR_POLL` | ingest | `off` stops looking for pair requests from the dashboard |
| `WA_BACKFILL`, `WA_AVATARS`, `WA_REUPLOAD` | ingest | `off` stops that background loop (rules 8, 10, 11) |
| `WA_SEND` | ingest | `off` stops sending queued texts, whatever the account's policy says |
| `LOG_LEVEL` | ingest | whatsmeow's log level, default `warn` |
| `WA_HUB_TOKENS` | app | the token file, else the Docker secret `/run/secrets/wa-hub-tokens`. None: `/v1` and `/mcp` answer 503 |
| `ACCESS_TEAM_DOMAIN`, `ACCESS_AUD`, `ACCESS_EMAILS` | app | Cloudflare Access for `/app/api`. Unset: `/app/api` answers 503 |
| `WA_HUB_DEV_IDENTITY` | app | dev only: an email `/app/api` trusts when Access is not configured |
| `CF_AI_ACCOUNT_ID`, `CF_AI_TOKEN` | app | Workers AI, for MCP `get_media` on documents and voice notes |
| `WA_HUB_PUBLIC_URL` | app | the origin MCP clients reach, for OAuth metadata. Unset: from each request |
| `WA_HUB_OAUTH` | app | `off` turns OAuth for `/mcp` off. Otherwise it's on whenever Access or the dev identity is, with its state in `DATA_DIR/oauth.db` |
| `ADVISOR_API_KEY` | app | the model gateway's key for the reply advisor, else the Docker secret `/run/secrets/advisor-key`. None: no advisor |
| `ADVISOR_BASE_URL`, `ADVISOR_MODEL` | app | the gateway (default Simpang) and the model (default `claude-opus-5-5`) |
| `WA_HUB_WEB_DIR` | app | the built dashboard (`web/dist`), served at `/app` when it holds `index.html` |
| `PORT`, `HOST` | app | default `3000` and `0.0.0.0` |

`POST /v1/.../media/:id/fetch` and MCP `get_media` queue a download with only the read
scope. That is the contract the dashboard and Claude rely on.

## Who may write

Three scopes: `read`, `triage` (notes, state, refs) and `send` (text messages). Everything
starts with `read` alone:

| Caller | Gets `send` when |
|---|---|
| The dashboard (Cloudflare Access) | always, on accounts with `policy.send` |
| A token from `wa-hub token mint` | minted with `--send` |
| An API key made on the Koneksi page | "Boleh kirim" is on for it |
| An MCP client signed in through OAuth | "Boleh kirim" is on for that connection |

`policy.send: true` in `accounts.json` is the outer switch per account, and
`policy.advisor: true` lets the reply advisor read the account. Both are off unless set.
MCP lists `send_message` only for a caller that may send. `POST
/v1/accounts/:account/chats/:id/messages { body }` queues a text (202), and `GET
.../chats/:id/outbox` shows it as queued, sending, sent or failed.

## Rules the socket keeps

1. Sends one thing to people, and only when asked: a plain text a person wrote in the
   dashboard, or a client with the `send` scope queued, on an account with `policy.send`
   (ADR 0009). One at a time with a short pause, each at most once (a send interrupted by
   a stop is marked failed, never retried), never later than 2 minutes after it was
   written, at most 20 a minute and 200 an hour per account. Nothing else: no media, no
   edits, no read receipts, no presence, no typing. `internal/guard` fails if a whatsmeow
   client import shows up outside `internal/ingest/wasocket` or a write method appears
   anywhere but the one text send there, and wasocket's own test fails if it calls a
   client method that isn't on its allowlist, or sends from a second place. What whatsmeow sends by itself, and can't be turned
   off: acks, delivery receipts (type `inactive`, because presence is never sent),
   retry receipts when a message fails to decrypt, `hist_sync` and `peer_msg` receipts to
   the account's own phone, prekey uploads, app state fetches and one `passive` IQ after
   connect. Baileys with `markOnlineOnConnect: false` sent the same. The only requests
   wa-hub makes itself are history from the account's own phone (rule 8), read-only
   profile photo lookups (rule 10) and media re-uploads from the account's own phone
   (rule 11), all on one pace (rule 9).
2. Its own pairing per account, never another bot's. Pairs with a code, never a QR.
3. Links as a desktop Chrome on macOS: device props `Os: "Mac OS"`, platform `CHROME`,
   `RequireFullSync`, and the name "Chrome (Mac OS)" under Linked devices. A Chrome
   device gets a short history on pairing (seen with Baileys on 2026-11-16: most chats
   came with one message); the backfill (rule 8) fetches the rest.
4. Reconnects back off from 5 s to 10 min with jitter, at most 6 dials an hour.
5. Parks on 401 (logged out), 403 (forbidden), 405 (client outdated), 440 (replaced) and
   463 (restricted): closes, records why in `health`, logs `PARKED: <reason>`, and idles.
   It never exits, so the restart policy can't loop it. whatsmeow deletes its own device
   store on a logout, so a 401 needs a new pairing and nothing else.
6. Downloads media per the account's policy (`all` at once, `on-demand` when first read,
   `none`). Kinds listed in `policy.skip` (say `["video"]`) are never downloaded, even
   when asked for: their rows keep only the facts, as with `none`. A link the CDN no longer serves (403, 404 or 410) isn't retried: it waits for
   the phone (rule 11), or becomes a placeholder when that's off or used up.
7. Writes a heartbeat (the `health` table) every 10 minutes, never on start.
8. Backfills history the way WhatsApp Web does when you scroll up: for each chat, newest
   first, it asks the phone for the 50 messages before the oldest one stored
   (`BuildHistorySyncRequest` sent with `SendPeerMessage`, to the account's own phone),
   one request in flight, until a request brings nothing older. A chat the phone doesn't
   answer is retried after 30 minutes and given up after three misses.
9. Paces every request it makes on its own like a person (`internal/ingest/pace.go`, one
   pace per account, shared by every background loop): a random 40 to 100 s between
   requests, a 10 to 20 minute break after every 15 to 25, at most 40 an hour and 400 a
   day, and nothing in the account's quiet hours (default 23:00 to 06:00 WITA). A full
   backfill takes days. That's the point.
10. Looks up profile photos the way WhatsApp Web does for its chat list: a read-only
    query for each chat's photo in the preview size, which nobody is notified of, in the
    pace slots the backfill leaves idle, newest chats first, again 6 to 8 days later. A
    hidden photo or none is recorded as no photo until the next refresh; a 429 stops
    lookups for 6 hours.
11. Asks the account's own phone to re-upload history media whose CDN link expired, the
    way WhatsApp Web does when you open an old photo: a media retry receipt
    (`SendMediaRetryReceipt`), then the phone's answer decrypted with
    `DecryptMediaRetryNotification`. No message, receipt or presence, nobody notified.
    Newest first, on the shared pace, at most 3 times per file, 6 hours apart.

## Develop

Never against production data. Everything runs on synthetic payloads in the 62800000xxxx
test range.

```bash
go test ./...                                   # the Go suite, Node contract goldens included
go vet ./...
go run ./cmd/wa-hub seed --worst                # data/vorneo/inbox.db + media-store: 28 chats, 2,062 messages
go run ./cmd/wa-hub seed --account personal     # a second account for the switcher
WA_HUB_DEV_IDENTITY=dev@example.com WA_HUB_TOKENS=data/tokens.json DATA_DIR=data \
  PORT=4829 HOST=127.0.0.1 go run ./cmd/wa-hub serve
pnpm dev:web                                    # http://127.0.0.1:5829/app/, proxies /app/api to 4829
```

Port 4829, not 4810: on the Mac mini, 4810 is production.

The dashboard alone:

```bash
pnpm check        # tsc over web/
pnpm test:web     # vitest
pnpm build:web    # web/dist, what the app image serves
```

After changing `accounts.json`, run `go run ./cmd/wa-hub compose` and commit
`compose.yaml` with it. `go test ./...` fails while it's stale.

Reproducible builds: `bash scripts/repro.sh` builds both binaries twice with the
Dockerfile's flags and compares them. An app-only change leaves the ingest binary, and so
its image layer, unchanged, which is why an app deploy doesn't reconnect any socket.

## Ingest by hand

Never with a pair number outside a real pairing (`docs/deploy.md`, runbook 5).

```bash
ACCOUNT_ID=vorneo DATA_DIR=$(mktemp -d) go run ./cmd/wa-hub-ingest   # parks: not paired, dials nothing
```
