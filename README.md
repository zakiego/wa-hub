# wa-hub

wa-hub archives the WhatsApp chats of several accounts and serves them to your apps and agents over REST and MCP, plus a dashboard to read and answer them. It reads everything and writes one thing: a text message a person asked it to send.

[Website](https://wa-hub.zakiego.com) · [Docs](https://wa-hub.zakiego.com/docs) · [Changelog](https://wa-hub.zakiego.com/docs/changelog)

> [!NOTE]
> wa-hub is experimental and still early. Things may change between releases. It links to WhatsApp as an unofficial device, so use it on numbers you're willing to risk.

![The wa-hub dashboard: the inbox of one account on the left and an open chat on the right, with demo data](docs/screenshots/inbox.png)

Each account gets its own linked device, its own database and its own media bucket. The socket behind each one acts like a person on WhatsApp Web: it paces every request, keeps quiet hours, and never sends read receipts, presence or typing.

The dashboard's reply advisor drafts replies in your voice, learned from what you sent before, and can read other MCP servers for context. It never sends on its own: you pick a draft, edit it and send it.

## Features

- Several WhatsApp accounts in one place, each paired with a code and linked as "Chrome (Mac OS)".
- The full archive: messages, edits, reactions, polls, media, contacts and profile photos, with history backfilled from your phone over days.
- REST under `/v1/accounts/:account/...` and a changes feed, with bearer tokens scoped to accounts and to `read`, `triage` or `send`.
- MCP at `/mcp` over streamable HTTP, with the same tokens or OAuth, so Claude can read and search your chats.
- A dashboard at `/app` that works like WhatsApp Web for every number: the chat list, the thread, stats, number health, adding and linking numbers, API keys and MCP connections.
- Reply drafts from the advisor, shown beside the thread, sent only when you send them.
- Per-account policy: which media to download, which kinds to skip, whether groups are kept, whether sending and the advisor are allowed.

## How it works

![How wa-hub fits together: WhatsApp feeds one ingest container per account, each ingest writes to that account's own database and bucket, and one app container serves REST at /v1, MCP at /mcp and the dashboard at /app to your apps, agents and you](docs/diagrams/architecture.svg)

wa-hub is two binaries from one image build. `wa-hub-ingest` runs once per account and holds that account's WhatsApp socket. `wa-hub` is the app: REST, MCP, OAuth, the dashboard files and the reply advisor, for every account. Storage is [Lumbung](https://github.com/zakiego/lumbung), one database and one bucket per account, or plain local files in development.

The ingest binary builds byte-identical when only the app changes, so deploying the app never reconnects a WhatsApp socket.

## Quick start

Try the dashboard on demo data. You need Go (the version in `apps/server/go.mod`), Node 24 and pnpm.

```bash
git clone https://github.com/zakiego/wa-hub && cd wa-hub
pnpm install
pnpm cli seed --worst     # data/vorneo/inbox.db and media: 28 chats, 2,062 messages
pnpm dev:server           # the app on 127.0.0.1:4829, with a dev identity
pnpm dev                  # the dashboard on http://127.0.0.1:5829/app/
```

The demo data is synthetic, in the `62800000xxxx` test range. [The docs](https://wa-hub.zakiego.com/docs/quickstart) walk through pairing a real account.

## Configuration

The dashboard adds a number: **Tambah nomor** makes the account, then the Status page pairs it. Nothing to edit and no redeploy. Those accounts go in `DATA_DIR/accounts.added.json` and keep their archive and media under `DATA_DIR/<account>/`, even with `LUMBUNG_URL` set ([ADR 0010](docs/adr/0010-accounts-added-from-the-dashboard.md)). One `ingest-added` container runs a socket for each, one process per account.

Accounts that need their own Lumbung database and bucket live in `accounts.json`:

```json
{
  "accounts": [
    {
      "id": "personal",
      "label": "Personal",
      "policy": { "media": "on-demand", "skip": ["video"], "groups": true, "send": true, "advisor": true }
    }
  ]
}
```

`policy.send` and `policy.advisor` are off unless set. After changing the file, run `pnpm compose` to regenerate `compose.yaml` and commit both. The list may be empty (`{"accounts": []}`) when every number comes from the dashboard.

Every variable is optional except `ACCOUNT_ID` for the ingest.

| Variable | Process | What |
|---|---|---|
| `WA_HUB_ACCOUNTS` | both | the registry file, default `./accounts.json` |
| `WA_HUB_ADDED_ACCOUNTS` | both | the accounts added from the dashboard, default `DATA_DIR/accounts.added.json` |
| `ACCOUNT_ID` | ingest | which account this process holds. `added` runs the supervisor for the accounts added from the dashboard |
| `LUMBUNG_URL` | both | the storage engine's base URL. Unset: local files under `DATA_DIR/<account>/` (`inbox.db`, `media-store/`) |
| `LUMBUNG_TOKEN_<ID>` | both | an account's Lumbung token, else the Docker secret `/run/secrets/lumbung-token-<id>` |
| `LUMBUNG_MAX_RPS` | both | requests a second each process sends Lumbung |
| `DATA_DIR` | both | default `/data`. The ingest keeps `whatsmeow.db` (the pairing) here, or in `DATA_DIR/<account>/` for an added account, and the app `oauth.db` and `hub.db` (API keys, MCP servers, advisor state) |
| `WA_PAIR_NUMBER` | ingest | digits, only while pairing. The dashboard's Status page pairs without it |
| `WA_PAIR_POLL` | ingest | `off` stops looking for pair requests from the dashboard |
| `WA_BACKFILL`, `WA_AVATARS`, `WA_REUPLOAD` | ingest | `off` stops that background loop |
| `WA_SEND` | ingest | `off` stops sending queued texts, whatever the account's policy says |
| `LOG_LEVEL` | ingest | whatsmeow's log level, default `warn` |
| `WA_HUB_TOKENS` | app | the token file, else the Docker secret `/run/secrets/wa-hub-tokens`. None: `/v1` and `/mcp` answer 503 |
| `ACCESS_TEAM_DOMAIN`, `ACCESS_AUD`, `ACCESS_EMAILS` | app | Cloudflare Access for `/app/api`. Unset: `/app/api` answers 503 |
| `WA_HUB_DEV_IDENTITY` | app | dev only: an email `/app/api` trusts when Access is not configured |
| `CF_AI_ACCOUNT_ID`, `CF_AI_TOKEN` | app | Workers AI, for MCP `get_media` on documents and voice notes |
| `WA_HUB_PUBLIC_URL` | app | the origin MCP clients reach, for OAuth metadata. Unset: from each request |
| `WA_HUB_OAUTH` | app | `off` turns OAuth for `/mcp` off. Otherwise it's on whenever Access or the dev identity is |
| `ADVISOR_API_KEY` | app | the model gateway's key for the reply advisor, else the Docker secret `/run/secrets/advisor-key`. None: no advisor |
| `ADVISOR_BASE_URL`, `ADVISOR_MODEL` | app | an OpenAI-compatible gateway and the model for the advisor |
| `WA_HUB_WEB_DIR` | app | the built dashboard (`apps/app/dist`), served at `/app` when it holds `index.html` |
| `PORT`, `HOST` | app | default `3000` and `0.0.0.0` |

### Who may write

Three scopes: `read`, `triage` (notes, state, refs) and `send` (text messages). Everything starts with `read` alone.

| Caller | Gets `send` when |
|---|---|
| The dashboard (Cloudflare Access) | always, on accounts with `policy.send` |
| A token from `wa-hub token mint` | minted with `--send` |
| An API key made on the Koneksi page | sending is turned on for it |
| An MCP client signed in through OAuth | sending is turned on for that connection |

MCP lists `send_message` only for a caller that may send. `POST /v1/accounts/:account/chats/:id/messages { body }` queues a text (202), and `GET .../chats/:id/outbox` shows it as queued, sending, sent or failed.

## Deployment

One `Dockerfile` builds two images: `--target app` and `--target ingest`. Both are `scratch` images with no shell. `compose.yaml` is generated from `accounts.json` (`pnpm compose`): one `app` service, one `ingest-<account>` service per account in the file, each with its own volume for the pairing, and one `ingest-added` service that runs the accounts added from the dashboard on the app's volume.

[`docs/deploy.md`](docs/deploy.md) is the runbook for the reference deploy: storage and tokens, secrets, the hostname and Access, the first deploy, pairing and re-pairing, backups and replay, rollback, and adding an account. [Self-hosting](https://wa-hub.zakiego.com/docs/self-hosting) in the docs has the same in general terms.

### Rules the socket keeps

1. Sends one thing to people, and only when asked: a plain text a person wrote in the dashboard, or a client with the `send` scope queued, on an account with `policy.send` (ADR 0009). One at a time with a short pause, each at most once (a send interrupted by a stop is marked failed, never retried), never later than 2 minutes after it was written, at most 20 a minute and 200 an hour per account. Nothing else: no media, no edits, no read receipts, no presence, no typing. `internal/guard` fails if a whatsmeow client import shows up outside `internal/ingest/wasocket` or a write method appears anywhere but the one text send there, and wasocket's own test fails if it calls a client method that isn't on its allowlist, or sends from a second place. What whatsmeow sends by itself, and can't be turned off: acks, delivery receipts (type `inactive`, because presence is never sent), retry receipts when a message fails to decrypt, `hist_sync` and `peer_msg` receipts to the account's own phone, prekey uploads, app state fetches and one `passive` IQ after connect. The only requests wa-hub makes itself are history from the account's own phone (rule 8), read-only profile photo lookups (rule 10) and media re-uploads from the account's own phone (rule 11), all on one pace (rule 9).
2. Its own pairing per account, never another bot's. Pairs with a code, never a QR.
3. Links as a desktop Chrome on macOS: device props `Os: "Mac OS"`, platform `CHROME`, `RequireFullSync`, and the name "Chrome (Mac OS)" under Linked devices. A Chrome device gets a short history on pairing; the backfill (rule 8) fetches the rest.
4. Reconnects back off from 5 s to 10 min with jitter, at most 6 dials an hour.
5. Parks on 401 (logged out), 403 (forbidden), 405 (client outdated), 440 (replaced) and 463 (restricted): closes, records why in `health`, logs `PARKED: <reason>`, and idles. It never exits, so the restart policy can't loop it. whatsmeow deletes its own device store on a logout, so a 401 needs a new pairing and nothing else.
6. Downloads media per the account's policy (`all` at once, `on-demand` when first read, `none`). Kinds listed in `policy.skip` (say `["video"]`) are never downloaded, even when asked for: their rows keep only the facts, as with `none`. A link the CDN no longer serves (403, 404 or 410) isn't retried: it waits for the phone (rule 11), or becomes a placeholder when that's off or used up.
7. Writes a heartbeat (the `health` table) every 10 minutes, never on start.
8. Backfills history the way WhatsApp Web does when you scroll up: for each chat, newest first, it asks the phone for the 50 messages before the oldest one stored (`BuildHistorySyncRequest` sent with `SendPeerMessage`, to the account's own phone), one request in flight, until a request brings nothing older. A chat the phone doesn't answer is retried after 30 minutes and given up after three misses.
9. Paces every request it makes on its own like a person (`internal/ingest/pace.go`, one pace per account, shared by every background loop): a random 40 to 100 s between requests, a 10 to 20 minute break after every 15 to 25, at most 40 an hour and 400 a day, and nothing in the account's quiet hours (default 23:00 to 06:00 WITA). A full backfill takes days. That's the point.
10. Looks up profile photos the way WhatsApp Web does for its chat list: a read-only query for each chat's photo in the preview size, which nobody is notified of, in the pace slots the backfill leaves idle, newest chats first, again 6 to 8 days later. A hidden photo or none is recorded as no photo until the next refresh; a 429 stops lookups for 6 hours.
11. Asks the account's own phone to re-upload history media whose CDN link expired, the way WhatsApp Web does when you open an old photo: a media retry receipt (`SendMediaRetryReceipt`), then the phone's answer decrypted with `DecryptMediaRetryNotification`. No message, receipt or presence, nobody notified. Newest first, on the shared pace, at most 3 times per file, 6 hours apart.

## Development

Never against production data. Everything runs on synthetic payloads in the `62800000xxxx` test range.

```bash
pnpm install
pnpm typecheck                  # tsc over every workspace package, then gofmt and go vet
pnpm test                       # vitest, then go test ./... (the contract goldens included)
pnpm build                      # the dashboard and the site, then go build ./...
bash scripts/repro.sh           # both binaries build byte-identical twice
pnpm site:dev                   # the landing page and docs
```

`pnpm cli <args>` builds `wa-hub` and runs it from the repo root, so `pnpm cli seed --account personal` adds a second account for the switcher and `pnpm cli token mint --name dev --accounts vorneo` mints a token. Run the ingest by hand only without a pair number, so it parks instead of dialing:

```bash
cd apps/server && ACCOUNT_ID=vorneo DATA_DIR=$(mktemp -d) WA_HUB_ACCOUNTS=../../accounts.json go run ./cmd/wa-hub-ingest
```

The layout:

```
apps/server/cmd/wa-hub          serve (default), token, replay, compose, seed, healthcheck
apps/server/cmd/wa-hub-ingest   one account per process
apps/server/internal/
  accounts      the registry (accounts.json) and per-account policy
  db            SQLite file and Lumbung over libSQL HTTP; schema in internal/schema
  objects       object store: Lumbung buckets, or local files in dev
  event         the wm.* events stored raw
  normalize     events to rows
  store         the archive writer
  replay        rebuild an archive from raw_events
  httpapi       REST and the dashboard files; tokens, access, queries, stats beside it
  mcpserver     MCP tools; internal/reader reads media for them (Workers AI)
  outbox        texts on their way out: the app queues, the ingest sends
  advisor       the reply advisor: drafts, learned style, MCP client
  hubdb         the app's own database: API keys, MCP servers, advisor state
  oauth         OAuth 2.1 for /mcp: discovery, registration, consent page, tokens
  ingest        pace, backoff, lifecycle, media, backfill, photos, re-upload
  ingest/wasocket   the only package that imports whatsmeow's client
  guard         tests that keep every WhatsApp write but the one text send out
  composegen    compose.yaml from accounts.json
  seed          the demo inbox
apps/app        the dashboard (Vite, React, ui-sdk)
apps/site       the landing page and docs (Next.js, Fumadocs)
```

Decisions live in [`docs/adr/`](docs/adr), the plan in [`docs/plan.md`](docs/plan.md). `AGENTS.md` has the conventions for coding agents.

## Contributing

Bug reports and small fixes are welcome. [CONTRIBUTING.md](CONTRIBUTING.md) has the setup and the conventions, and the [code of conduct](CODE_OF_CONDUCT.md) applies. Report a vulnerability privately, the way [SECURITY.md](SECURITY.md) describes.

## License

[MIT](LICENSE)
