# wa-inbox

The Vorneo WhatsApp inbox's half on the Mac mini: a read-only Baileys companion that
archives every chat on the Vorneo number into Lumbung, and the API vorneo's admin reads
it through. Design and decisions: [`docs/design/vorneo-whatsapp-ingest.md`](../../../docs/design/vorneo-whatsapp-ingest.md),
round 4. How the pieces fit: [`docs/reference/wa-inbox.md`](../docs/reference/wa-inbox.md).

```
HP Vorneo (Business app) ── linked device "Mac OS / Chrome", read-only
   │
Mac mini, OrbStack, compose project vorneo-wa (zaki-selfhost)
  ingest      src/ingest/  Baileys 7.0.0-rc14 → Lumbung database vorneo-wa, media → bucket vorneo-wa
  app         src/api/     wa-api (Hono) on 127.0.0.1:4809, reads/writes the same database,
                           streams media to vorneo
  volume      vorneo-wa_data: wa-auth/ only (the pairing)
   │ both reach Lumbung on loopback (host.docker.internal:4805), never the tunnel
   │ cloudflared tunnel mac-mini-m4-opencode → vorneo-wa-api.zakiego.com, behind Access
   ▼
vorneo Worker /admin/whatsapp/inbox/   ·   d1-guard cron → /health every 5 min
```

Its own pnpm project (pnpm 12, Node 24), so the Docker build installs four packages
instead of all of vorneo. Node runs the TypeScript directly; there is no build step.

Storage is Lumbung (the `lumbung` skill), the self-hosted libSQL engine on the same mini:

- The database through `@libsql/client` at `<LUMBUNG_URL>/libsql/vorneo-wa/main/`.
- Media through Lumbung's object API, bucket `vorneo-wa`. wa-api serves it on
  `/v1/media/<key>` and vorneo's media route passes it on, so the Worker needs no
  bucket binding.
- Without `LUMBUNG_URL` both fall back to local files under `DATA_DIR` (`inbox.db` and
  `media-store/`). That's how tests and the demo run.

Lumbung rate limits each token (50 requests a second by default) and every statement is
a request, so each process paces itself (`LUMBUNG_MAX_RPS`, default 20; ingest and
wa-api share one token) and retries a refused transaction from the start. Lumbung also
holds its one writer for a whole transaction, so ingest applies history 10 messages per
transaction. A big first history sync is slow for both reasons: hours, not minutes.

Env, all optional: `LUMBUNG_URL`, `LUMBUNG_DATABASE` (default `vorneo-wa`),
`LUMBUNG_BUCKET` (default `vorneo-wa`), `LUMBUNG_TOKEN` (else the Docker secret
`/run/secrets/lumbung-token`), `LUMBUNG_MAX_RPS`, `DATA_DIR`, plus `WA_API_TOKEN`,
`PORT`, `HOST`, `WA_PAIR_NUMBER`, `WA_BACKFILL`, `WA_AVATARS`, `WA_REUPLOAD` and `LOG_LEVEL`.

## Rules the socket keeps

1. Never sends to people. No messages, no read receipts, no presence. `test/ingestor.test.ts`
   fails if any write method appears in `src/`. The only requests out are history from the
   account's own phone (rule 8), read-only profile photo lookups (rule 10) and media
   re-uploads from the account's own phone (rule 11), all on one pace (rule 9).
2. Its own pairing, never the bot's (the Vorneo Agent's WhatsApp bot, removed on 2026-11-17).
3. Links as `Browsers.macOS("Chrome")` with `syncFullHistory`. `macOS("Desktop")` would
   get the fullest history, but WhatsApp now closes its registration with 428 before a
   pairing code (2026-11-16), and a "Chrome" device gets only the last message of each
   chat on pairing (seen 2026-11-16: 530 of 540 chats came with exactly one).
4. Reconnects back off from 5 s to 10 min with jitter, at most 6 dials an hour.
5. Parks on 401 (logged out), 403, 440 (replaced) and 463 (restricted): closes, records
   why in `health`, and idles. It never exits, so the restart policy can't loop it.
6. Downloads media at once (live first, history one at a time). A link the WhatsApp CDN
   no longer serves (403, 404 or 410: it expired) isn't retried: it waits for the phone
   (rule 11), or becomes a placeholder when that's off or used up.
7. Writes a heartbeat (the `health` table) every 10 minutes, never on start.
8. Backfills history the way WhatsApp Web does when you scroll up (`src/ingest/backfill.ts`):
   for each chat, newest first, it asks the phone for the 50 messages before the oldest one
   stored, one request in flight, until a request brings nothing older. A chat the phone
   doesn't answer is retried after 30 minutes and given up after three misses. Progress is
   "Tarik riwayat" on the status page. `WA_BACKFILL=off` stops it.
9. Paces every request it makes on its own like a person, not a script
   (`src/ingest/pace.ts`, one pace for the whole account, shared by every background loop):
   a random 40 to 100 s between requests, a 10 to 20 minute break after every 15 to 25, at
   most 40 an hour and 400 a day, and nothing from 23:00 to 06:00 WITA (the morning start
   drifts up to 30 minutes). Speed doesn't matter here, not getting flagged does: a full
   backfill takes days. The backfill and the photo lookups share that one budget, so the
   account as a whole never makes more than one request every 40 s, 40 an hour or 400 a
   day, and one at a time: the backfill goes first, and photos take the slots it leaves
   idle while its chats wait out a retry. Media re-uploads (rule 11) take their turn on
   the same pace.
10. Looks up profile photos the way WhatsApp Web does for its chat list
    (`src/ingest/avatars.ts`): a read-only query to WhatsApp's server for each chat's photo
    (people and groups), in the 96 px "preview" size, which nobody is notified of. It runs
    beside the backfill in the pace slots the backfill doesn't use (never while a backfill
    chat is due or a request is out), newest chats first, and asks each chat
    again 6 to 8 days later. The bytes are downloaded at once (the URL expires) into the
    bucket under `avatars/`. A hidden photo (privacy "My contacts", 401) or none (404) is
    recorded as no photo until the next refresh. A timeout is retried after 12 hours, and
    a rate-overlimit (429) stops lookups for 6 hours. With about 550 chats the first pass
    takes about two days (the 400-a-day cap). `WA_AVATARS=off` stops it.
11. Asks the account's own phone to re-upload history media whose CDN link has expired
    (`src/ingest/reupload.ts`), the way WhatsApp Web does when you open an old photo: a
    media-retry request that the phone answers by uploading the file again, with no
    message, receipt or presence and nobody notified. Nothing to do by hand; it works while
    the phone is online and still has the file. Newest first, on the shared pace. A file
    the phone no longer has becomes a placeholder; one it doesn't answer is asked again
    after 6 hours, at most 3 times; a rate-overlimit (429) stops requests for 6 hours.
    Items waiting count as "Media antre" on the status page. `WA_REUPLOAD=off` stops it,
    and expired links then become placeholders as before.

## Develop

Never against production data. Everything runs on synthetic Baileys payloads.

```bash
cd apps/vorneo/wa-inbox
pnpm test                               # node --test, 90 cases
pnpm check                              # tsc
node scripts/seed-demo.ts --worst       # data/inbox.db + data/media-store: 28 chats, 2,062 messages
WA_API_TOKEN=dev-wa-token DATA_DIR=data PORT=4819 HOST=127.0.0.1 node src/api/main.ts
```

Port 4819, not 4809: on the Mac mini, 4809 is the production wa-api.

Then in `apps/vorneo/.dev.vars`: `WA_API_URL="http://127.0.0.1:4819"` and
`WA_API_TOKEN="dev-wa-token"`, and `/admin/whatsapp/inbox/` on the dev server shows the
demo inbox, photos and voice notes included (served from `data/media-store`).

`node_modules` in a workspace: don't `pnpm install` here (see the root AGENTS.md). Install
into a temp folder with `pnpm install --ignore-scripts` and symlink it in. A dependency
change regenerates `pnpm-lock.yaml` with pnpm 12, whose default `minimumReleaseAge`
rejects anything published in the last 24 hours, which is why `@hono/node-server` is
pinned to 2.1.7.

## Runbooks

Zaki does these. Each is short on purpose.

### 1. Lumbung token

The database `vorneo-wa` and the bucket `vorneo-wa` exist, and so does the token (all
made 2026-11-16): `vorneo-wa-inbox`, with write grants on just those two, stored at
`~/.secrets/vorneo-wa/lumbung-token` (mode 600). compose mounts that file as a Docker
secret in both containers, so the token is never in an env file or the checkout.

To rotate it, make a new token with the same two grants (dashboard, Tokens), replace the
file, `docker compose up -d`, then revoke the old one.

### 2. Tunnel hostname and Access

```bash
~/.agents/skills/zaki-selfhost/scripts/add-host.sh vorneo-wa-api.zakiego.com 4809 "Vorneo WhatsApp inbox API"
~/.agents/skills/zaki-selfhost/scripts/restart-tunnel.sh
```

Zero Trust, Access, Applications: a self-hosted app on `vorneo-wa-api.zakiego.com`, with
one policy, action Service Auth, including two service tokens:

- `vorneo-wa-inbox (vorneo Worker)`: goes to vorneo's Pages secrets
- `vorneo-wa-inbox (d1-guard)`: goes to d1-guard's secrets

No identity login rules. A browser hitting the hostname gets Access's block page.

Check: `curl -sI https://vorneo-wa-api.zakiego.com/health` answers 302 or 403 without
the token, and with `-H "CF-Access-Client-Id: …" -H "CF-Access-Client-Secret: …"` answers
200.

### 3. Secrets

No env file: every secret on the mini is a file in `~/.secrets/vorneo-wa/` (mode 600),
mounted by compose as a Docker secret.

```bash
umask 077 && openssl rand -base64 32 | tr -d '\n' > ~/.secrets/vorneo-wa/wa-api-token
```

vorneo (from `apps/vorneo`), the same bearer plus vorneo's own Access service token:

```bash
npx wrangler@4 pages secret put WA_API_TOKEN --project-name vorneo < ~/.secrets/vorneo-wa/wa-api-token
npx wrangler@4 pages secret put WA_ACCESS_CLIENT_ID --project-name vorneo
npx wrangler@4 pages secret put WA_ACCESS_CLIENT_SECRET --project-name vorneo
```

d1-guard (from `infra/d1-guard`), its own service token:

```bash
npx wrangler@4 secret put WA_ACCESS_CLIENT_ID
npx wrangler@4 secret put WA_ACCESS_CLIENT_SECRET
```

The d1-guard check stays off until both are set, so set them once wa-api answers.

### 4. Deploy

```bash
gh repo clone zakiego/kalimantan-sites-group ~/selfhost/vorneo-wa
~/.agents/skills/zaki-selfhost/scripts/deploy.sh ~/selfhost/vorneo-wa/apps/vorneo/wa-inbox
```

`deploy.sh` waits for `app` (wa-api) to be healthy and keeps `vorneo-wa:prev` for
rollback. The ingest image is rebuilt only when `src/ingest/` or `src/shared/` changed,
so an API-only deploy keeps the WhatsApp socket up. Add the row to the zaki-selfhost
Apps table (port 4809, volume `vorneo-wa_data`, Lumbung database and bucket
`vorneo-wa`), and `https://vorneo-wa-api.zakiego.com/health` to m4-alerts' `http` list
if you want the local watchdog too.

A merge to `main` deploys this app on its own, through the zaki-selfhost webhook
(webhook-m4, "Auto-deploy" in that skill). It's a gated app there, because each deploy
can reconnect the WhatsApp socket:

- Only a push that touches `apps/vorneo/wa-inbox/` deploys. Any other merge just
  fast-forwards the checkout.
- No deploy from 23:00 to 06:00 WITA. A merge in that window deploys at 06:01.
- At least 30 minutes between deploys. Merges in between collapse into one deploy.

The webhook log is `~/Library/Logs/zaki-selfhost/webhook.log`. To deploy at once
instead of waiting, run the `deploy.sh` line above by hand.

### 5. Pair the Vorneo number

1. Start ingest with the number from the shell, so it's never stored:
   `cd ~/selfhost/vorneo-wa/apps/vorneo/wa-inbox && WA_PAIR_NUMBER=62xxxxxxxxxx docker compose up -d ingest`
2. `docker compose logs --tail 20 ingest` prints `PAIRING CODE for 62…: ABCD-EFGH`
3. On the Vorneo phone: WhatsApp Business, Linked devices, Link a device, Link with phone
   number instead, type the code. The code expires in about a minute; ingest asks for a
   new one by itself, up to 5 times, then parks.
4. The log says `connected as …`. History sync runs for minutes to hours; `/admin/whatsapp/inbox/status/`
   shows it moving to Selesai and media draining.
5. `docker compose up -d ingest` once more, without the number. Spot-check 20 chats
   against the phone.

The phone must open WhatsApp at least every 14 days or the companion drops.

### 6. Re-pair after it parks

The Status page and the d1-guard email say why. For 401 (logged out) or 440 (replaced):

```bash
cd ~/selfhost/vorneo-wa/apps/vorneo/wa-inbox
docker compose stop ingest
docker compose run --rm --no-deps --entrypoint sh ingest -c 'mv /data/wa-auth /data/wa-auth.old-$(date +%s)'
# then step 5
```

For 403 or 463 (restricted or banned), stop: `docker compose stop ingest`, and decide
before re-linking (design doc, "If the number gets a warning").

### 7. Backups and restore

The inbox is in Lumbung, so it's backed up with everything else there: Lumbung's nightly
backup (launchd `com.zakiego.lumbung-backup`, see `~/selfhost/lumbung/ops/README.md`) and
any snapshot you take. Take one before a risky change (MCP `lumbung.create_snapshot`, or
the dashboard).

Restoring a snapshot makes a new branch. To check one, or to rebuild after a normalizer
fix, replay its `raw_events` into a fresh branch and compare. Replay refuses `main` as a
target, since ingest writes there:

```bash
node src/ingest/replay.ts lumbung:vorneo-wa/<snapshot branch> lumbung:vorneo-wa/replay-check
```

Everything sits on the mini's one disk. Lumbung's backups cover a bad write or a damaged
branch, not a lost mini. Nothing here copies them offsite yet.

The pairing (`wa-auth/`) lives only in the `vorneo-wa_data` volume. After losing it, pair
again (step 5); Baileys catches up on messages from the last 14 days.

### Everyday

```bash
cd ~/selfhost/vorneo-wa/apps/vorneo/wa-inbox
docker compose ps
docker compose logs --tail 100 ingest      # or app; never -f in an agent shell
docker compose restart app                 # the API; the socket stays up
```

Rollback after a bad API deploy: `docker tag vorneo-wa:prev vorneo-wa:latest && docker compose up -d --no-build app`.
A schema the code doesn't know makes both processes refuse to open the database, so a
rollback past a migration fails loudly instead of writing a wrong shape.

| Symptom | Cause and fix |
|---|---|
| Inbox says "Mac mini offline" | wa-api or the tunnel is down. `docker compose ps`, then the tunnel. |
| Status: "Berhenti, perlu ditautkan ulang" | Parked. Runbook 6. |
| Status: no heartbeat for 15 minutes | ingest crashed or hangs. `docker compose logs ingest`, then `docker compose restart ingest`. |
| Media stays "sedang diunduh" | The Lumbung token is missing or lacks the bucket grant. ingest logs the object PUT's status. |
| Everything fails, logs show `ECONNREFUSED` on `host.docker.internal:4805` | Lumbung is down. `docker compose ps` in `~/selfhost/lumbung`. |
| "Cloudflare Access menolak token layanan" | vorneo's `WA_ACCESS_CLIENT_*` secrets don't match the Access policy. |
| Event gagal diproses > 0 | A Baileys payload the normalizer couldn't apply. Fix, then replay into a fresh branch (runbook 7) and check it. |
