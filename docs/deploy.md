# Deploying wa-hub

Runbooks for the Mac mini, in the order a first deploy needs them. Zaki runs these: they
touch Lumbung tokens, secrets, the tunnel, Access and a phone. Each is a few commands.

What gets deployed (zaki-selfhost, compose project `wa-hub`, checkout `~/selfhost/wa-hub`):

| Service | Image | What |
|---|---|---|
| `app` | `wa-hub:latest` (rollback `wa-hub:prev`) | REST, MCP and the dashboard for every account, on `127.0.0.1:4810` |
| `ingest-<id>` | `wa-hub-ingest:latest` | One read-only WhatsApp socket per account, volume `wa-hub_<id>` (only `whatsmeow.db`, the pairing) |

Both images are `scratch`: no shell. Where an old runbook said `docker compose exec app sh`,
run a subcommand instead:

```bash
docker compose run --rm --no-deps --entrypoint /wa-hub app <subcommand>
```

Rows and media live in Lumbung, one database and one bucket per account (ADR 0002):
`vorneo-wa` for vorneo, `wa-personal` for personal.

## 1. Lumbung databases, buckets and tokens

`vorneo-wa` (database and bucket) exists. Create the personal ones with an instance admin
token, then one token per account with write grants on just its own database and bucket:

```bash
lumbung --url http://127.0.0.1:4805 db create wa-personal
lumbung --url http://127.0.0.1:4805 bucket create wa-personal
lumbung --url http://127.0.0.1:4805 token create --name wa-hub-vorneo --grant db=vorneo-wa:write --grant bucket=vorneo-wa:write
lumbung --url http://127.0.0.1:4805 token create --name wa-hub-personal --grant db=wa-personal:write --grant bucket=wa-personal:write
lumbung --url http://127.0.0.1:4805 token create --name wa-hub-pre-deploy --grant db=vorneo-wa:admin --grant db=wa-personal:admin
```

The last one is optional. `scripts/pre-deploy.sh` uses it only to delete its own old
snapshots, which needs admin on the database. Without it, old `pre-deploy-*` snapshots
pile up and the deploy log warns each time.

Each token is printed once. Paste it straight into its file in step 2. Don't reuse
`~/.secrets/vorneo-wa/lumbung-token`: vorneo-wa keeps its own until it's removed.

## 2. Secrets

Every secret but one is a file in `~/.secrets/wa-hub/` (mode 600). `compose.yaml` mounts
them as Docker secrets, so they're not in the checkout or an env file. The exception is
`CF_AI_TOKEN`, which goes in `.env` below: compose refuses to start anything when a
secret's file is missing, and Workers AI is optional, so it's an env var instead. Treat
`.env` as a secret file for that reason (mode 600, never committed).

| File | Mounted in | What |
|---|---|---|
| `lumbung-token-vorneo` | `app`, `ingest-vorneo` | the `wa-hub-vorneo` token from step 1 |
| `lumbung-token-personal` | `app`, `ingest-personal` | the `wa-hub-personal` token |
| `tokens.json` | `app` | wa-hub's own bearer tokens, hashed (ADR 0004) |
| `lumbung-admin-token` | none, read by `scripts/pre-deploy.sh` on the host | optional: the `wa-hub-pre-deploy` token, to prune old snapshots |

```bash
mkdir -p ~/.secrets/wa-hub && chmod 700 ~/.secrets/wa-hub
umask 077
pbpaste | tr -d '\n' > ~/.secrets/wa-hub/lumbung-token-vorneo     # after copying the token
pbpaste | tr -d '\n' > ~/.secrets/wa-hub/lumbung-token-personal
echo '{"tokens":[]}' > ~/.secrets/wa-hub/tokens.json
```

Mint a wa-hub token once the image exists (after step 4). It prints the token once:

```bash
docker run --rm --user "$(id -u)" -v ~/.secrets/wa-hub:/s --entrypoint /wa-hub wa-hub:latest \
  token mint --file /s/tokens.json --name vorneo-worker --accounts vorneo
docker run --rm --user "$(id -u)" -v ~/.secrets/wa-hub:/s --entrypoint /wa-hub wa-hub:latest \
  token mint --file /s/tokens.json --name claude-mcp --accounts '*'
```

`--triage` adds note and state writes. `token list` and `token revoke <id>` work the same
way. The app re-reads the file on change, so no restart.

Settings go in `~/selfhost/wa-hub/.env`, which compose reads for the `${...}` in
`compose.yaml`. Create it in Terminal (`cd ~/selfhost/wa-hub && umask 077 && nano .env`):

```
ACCESS_TEAM_DOMAIN=<team>.cloudflareaccess.com
ACCESS_AUD=<the Access app's AUD tag, step 3>
ACCESS_EMAILS=<Zaki's email>
CF_AI_ACCOUNT_ID=<Cloudflare account id, for MCP get_media on documents and voice notes>
CF_AI_TOKEN=<a Workers AI token>
```

Without the `ACCESS_*` lines `/app/api` answers 503 and the dashboard shows nothing. Without
the `CF_AI_*` lines MCP `get_media` returns images only.

## 3. Hostname and Access

```bash
~/.agents/skills/zaki-selfhost/scripts/add-host.sh wa-hub.zakiego.com 4810 "wa-hub: WhatsApp archive, REST, MCP and dashboard"
~/.agents/skills/zaki-selfhost/scripts/restart-tunnel.sh
```

Zero Trust, Access, Applications: a self-hosted app on `wa-hub.zakiego.com`, path `app`
(so `/app` and everything under it), one Allow policy with Zaki's email. Copy its AUD tag
into `ACCESS_AUD` (step 2). `/v1`, `/mcp`, `/livez` and `/health` stay outside Access:
they check wa-hub's bearer token or need none. Keep `/.well-known` and `/oauth` outside
too: claude.ai calls them from its servers (ADR 0008). The app still verifies the Access JWT
on `/app/api` and on the OAuth consent page, `/app/oauth/authorize`; the dashboard's HTML
and JS are served without it.

Check:

```bash
curl -s https://wa-hub.zakiego.com/livez                     # 200
curl -sI https://wa-hub.zakiego.com/app/ | head -1           # 302 to Access
curl -s https://wa-hub.zakiego.com/v1/accounts -H "Authorization: Bearer <token>"
curl -s https://wa-hub.zakiego.com/.well-known/oauth-protected-resource/mcp   # resource .../mcp
curl -sI -X POST https://wa-hub.zakiego.com/mcp | grep -i www-auth            # resource_metadata=...
```

### Connect Claude

claude.ai, Settings, Connectors, Add custom connector: paste `https://wa-hub.zakiego.com/mcp`,
leave the client ID and secret empty, Connect. Access asks for the email, then the consent
page asks which accounts Claude reads. Connected clients show on the Status page under MCP,
each with Cabut to revoke it. Their state is `oauth.db` in volume `wa-hub_app-data`; losing
it only means connecting again.

### The site on the same hostname

The landing page and the docs (`apps/site`) don't run on the mini. The Cloudflare Pages
project `wa-hub-site` (Zakiego Lab, Git-connected) builds them on every merge to `main`
that touches `apps/site`, into `wa-hub-site.pages.dev`.

The Worker `wa-hub-edge` (`apps/edge`, Workers Builds from `main`) sits on the route
`wa-hub.zakiego.com/*`. It sends `/app`, `/v1`, `/api/v1`, `/mcp`, `/livez`, `/health`,
`/oauth` and `/.well-known` on to the tunnel untouched, and serves everything else (`/`,
`/docs`, `/llms.txt`) from Pages. A new top-level path on the server must be added to
`apps/edge/src/routing.ts`, or the site answers it with a 404. Access still runs in front
of `/app` before the Worker.

Check:

```bash
curl -s -o /dev/null -w '%{http_code}\n' https://wa-hub.zakiego.com/docs   # 200, from Pages
curl -s https://wa-hub.zakiego.com/livez                                    # ok, from the server
```

Remove the Worker's route to send the whole hostname back to the tunnel.

## 4. First deploy

```bash
gh repo clone zakiego/wa-hub ~/selfhost/wa-hub
~/.agents/skills/zaki-selfhost/scripts/deploy.sh wa-hub
```

`deploy.sh` runs `scripts/pre-deploy.sh` first: a Lumbung snapshot of every account's
database, labelled `pre-deploy-<UTC time>`. A failed snapshot stops the deploy. A
snapshot is a full copy, so it's skipped when the database's `PRAGMA user_version`
already equals the checkout's migration count (the deploy runs no migration), and only
the newest 3 `pre-deploy-*` snapshots per database are kept. It then
builds both images, waits for `app` to be healthy (`/wa-hub healthcheck`, which asks
`/livez`) and keeps `wa-hub:prev`.

The first `up` also starts one ingest per account. Each one parks at once with
`PARKED: not paired` and dials nothing until step 5 (the dashboard's Tautkan ulang, or the shell).
It starts `ingest-added` too, which runs nothing until an account is added from the
dashboard (runbook 10).

Then:

1. Add the row to zaki-selfhost's Apps table: port 4810, host `wa-hub.zakiego.com`, Go
   app and ingest (scratch images), volumes `wa-hub_vorneo` and `wa-hub_personal`, secrets
   in `~/.secrets/wa-hub`, gated auto-deploy.
2. Add `https://wa-hub.zakiego.com/livez` to the `http` list in
   `~/.agents/skills/m4-alerts/config.default.json`.
3. Gated auto-deploy, because a deploy that changes the ingest binary reconnects every
   socket. In `~/.agents/skills/zaki-selfhost/webhook/apps.json`:

   ```json
   "zakiego/wa-hub": {
     "app": "wa-hub",
     "paths": ["apps/server/", "apps/app/", "Dockerfile", "compose.yaml", "accounts.json", "package.json", "pnpm-lock.yaml"],
     "quietHours": { "tz": "Asia/Makassar", "from": 23, "to": 6 },
     "minGapMinutes": 30
   }
   ```

   Restart the receiver (`launchctl kickstart -k gui/$(id -u)/id.zakiego.selfhost-webhook`),
   then create the GitHub webhook on `zakiego/wa-hub` with the `gh api` command in the
   zaki-selfhost skill ("Add a repo", step 3).

An app-only change builds a byte-identical ingest binary (`scripts/repro.sh` shows it), so
the ingest image doesn't change and compose leaves the sockets up.

## 5. Pair an account

Only after step 7 for vorneo. Never two of our devices on one number.

### From the dashboard (default)

1. Open `https://wa-hub.zakiego.com/app/<id>/status`. A parked account that a pairing fixes
   (logged out, not paired, pairing failed) shows **Tautkan ulang**.
2. Type the number (`0851-...`, `+62 851...` and `62851...` all work; the form shows what
   it will use). If the archive was linked to another number, the button says
   **Tautkan nomor baru**: that mixes two numbers in one archive, so check first.
3. Within about 5 s the ingest takes the request and the page shows the code, with a
   countdown. On the phone: WhatsApp, Perangkat tertaut, Tautkan perangkat, Tautkan dengan
   nomor telepon, type the code. The device shows up as "Chrome (Mac OS)".
4. A code that runs out is replaced by itself (up to 5 times), or press **Minta kode baru**.
   **Batal** stops the pairing and parks the ingest again.
5. The page switches to Tersambung once the phone links. Then follow step 4 and 5 of the
   shell path below for the history sync. No recreate is needed afterwards: the number
   lives only in the `pair_requests` row and is cleared when the request ends (paired,
   failed, cancelled, or 10 minutes after the click).

How it works: the app writes the request into the account's database
(`pair_requests`, one row per account), the parked ingest polls it every 5 s, and writes
the code back (`internal/pairing`). Only the dashboard (Cloudflare Access) can start one;
`/v1` and `/mcp` get 404. The app refuses a number another account holds or is pairing.
"Ingest belum menjawab" on the page means the ingest container isn't running, or runs a
build from before this, or has `WA_PAIR_POLL=off`.

### From the shell (fallback)

1. Start that account's ingest with the number from the shell, so it's never stored:

   ```bash
   cd ~/selfhost/wa-hub
   WA_PAIR_NUMBER_PERSONAL=62xxxxxxxxxx docker compose up -d ingest-personal
   ```

2. `docker compose logs --tail 20 ingest-personal` prints
   `[ingest] PAIRING CODE for 62…xxxx: ABCD-EFGH` (the number is masked in the log).
3. On the phone: WhatsApp, Linked devices, Link a device, Link with phone number instead,
   type the code. The device shows up as "Chrome (Mac OS)". The code expires in about a
   minute; ingest asks for a new one by itself, up to 5 times, then parks.
4. The log says `[ingest] connected as 62...`. History sync runs for minutes to hours;
   the dashboard's status page shows it moving to done and media draining. WhatsApp sends
   the initial history once. Each blob is written to `raw_events` as it arrives, so a
   restart doesn't lose it: the next start applies what was left
   (`[ingest] applied N events left from the last stop`). Still, don't restart the
   container during the sync without a reason.
5. Hold deploys until the status page shows history done. A deploy runs
   `docker compose up -d` without `WA_PAIR_NUMBER_PERSONAL` in its shell, so it recreates
   the container. Don't merge anything that triggers a deploy (the `paths` in step 4) in
   that window.
6. Once history is done, recreate the container without the number:

   ```bash
   docker compose up -d ingest-personal
   ```

`pairing code request failed: ... 400` means WhatsApp refused the number as written. Check
it's digits only with the country code (`62...`, no `+`, no leading `0`), then step 1 again.
From the dashboard the same refusal ends the request at once and shows on the page; fix
the number and press Tautkan ulang again.

The phone must open WhatsApp at least every 14 days or the linked device drops.

## 6. Re-pair after it parks

The status page and the log (`PARKED: <reason>`) say why. By code:

| Code | Meaning | Do |
|---|---|---|
| 401 | logged out: the phone unlinked this device | **Tautkan ulang** on the status page (step 5). whatsmeow already deleted its device store, nothing to clear. |
| 440 | replaced: another session took over | Find what else is linked as this device, then pair again from the shell (step 5). The dashboard doesn't offer it. |
| 403, 463 | restricted or banned | Stop: `docker compose stop ingest-<id>`. Decide before re-linking. No dashboard button. |
| 405 | client outdated | Update whatsmeow (`go get go.mau.fi/whatsmeow@<new version>`), test, merge, deploy. The pairing survives. |
| `not paired` | no device yet | **Tautkan ulang** (step 5). |
| `pairing failed ...`, `pairing request expired ...`, `pairing cancelled ...` | a dashboard pairing that didn't finish | **Tautkan ulang** again. |
| `pair request refused: the device store still holds a device` | asked to pair while whatsmeow still has a device | Move the device store aside (below), restart the container, then Tautkan ulang. |

If the device store is damaged rather than logged out, move it aside and pair again:

```bash
docker compose stop ingest-<id>
docker run --rm -v wa-hub_<id>:/data alpine sh -c 'mv /data/whatsmeow.db /data/whatsmeow.db.old-$(date +%s)'
```

## 7. The vorneo cutover

A re-pair, not a volume copy: Baileys' `wa-auth/` and whatsmeow's device store are
different formats (ADR 0007). Needs the Vorneo phone, in a quiet window.

Until then vorneo is not in `accounts.json`, on purpose: wa-hub's first open migrates a
database to the current schema, and the old vorneo-wa containers refuse to start on a
schema newer than theirs. So vorneo-wa keeps running untouched. Step 0 of the cutover adds
it back, in a commit to `main` that deploys:

```json
{ "id": "vorneo", "label": "Vorneo", "database": "vorneo-wa", "bucket": "vorneo-wa" }
```

Then `pnpm compose`, and in `apps/server/internal/accounts/accounts_test.go` turn
`TestShippedAccountsJSONParses` back to expecting vorneo.

The Vorneo site reads the inbox from the old app (`vorneo-wa-api.zakiego.com`), and that
app stops working once the migration runs. So the site's switch to wa-hub (plan phase 9,
a PR in kalimantan-sites-group) is ready before the window and merges inside it.

Before the window:

- Mint the site's token: `wa-hub token mint --name vorneo-site --accounts vorneo` (add
  `--triage` if the site writes triage state or notes). Its secret goes in a file under
  `~/.secrets/wa-hub/`, never in the transcript.
- The kalimantan-sites-group PR is open and green, not merged.
- The step 0 commit is on a branch, not merged.

In the window, in this order:

1. `lumbung --url http://127.0.0.1:4805 snapshot create --db vorneo-wa --label before-cutover`.
2. Stop the old ingest: `cd ~/selfhost/vorneo-wa/apps/vorneo/wa-inbox && docker compose stop ingest`.
3. On the Vorneo phone, Linked devices: unlink the old "Chrome (Mac OS)" device. Only now
   is the number free of our devices.
4. Merge step 0 and deploy (`deploy.sh wa-hub`). The pre-deploy snapshot runs, the app
   migrates `vorneo-wa` to the current schema, and `ingest-vorneo` parks as not paired.
5. Pair `ingest-vorneo` (step 5, with `WA_PAIR_NUMBER_VORNEO`). It writes into the same
   `vorneo-wa` database, so the archive carries on. Messages dedupe on
   `(account_id, wa_message_id)`.
6. Merge and deploy the kalimantan-sites-group PR, then stop the old app:
   `docker compose stop app` in the old checkout.
7. Check a new message lands, the backfill starts (status page), and the Vorneo admin's
   inbox link and MCP tools answer.
8. Keep the `vorneo-wa` containers stopped, not removed, for 7 days as the rollback. Don't
   start its ingest again while `ingest-vorneo` is linked. A rollback after step 4 means
   restoring the `before-cutover` snapshot, since the old code refuses the new schema.
9. After 7 days: remove `zakiego/kalimantan-sites-group` from `webhook/apps.json` and the
   vorneo-wa row from the Apps table, then remove vorneo-wa (zaki-selfhost, "Removing an
   app").

`ingest-vorneo` gets the new volume `wa-hub_vorneo`. Never mount `vorneo-wa_data`: it holds
Baileys' files, owned by another uid.

## 8. Backups and replay

The archive is in Lumbung, so Lumbung's nightly backup covers it, and every deploy takes a
snapshot per account in `accounts.json` first when it brings a new migration. Accounts added
from the dashboard are files in the `wa-hub_app-data` volume (`/data/<id>/`), so neither
covers them: back that volume up, and copy `/data/<id>/inbox.db` before a deploy that brings
a migration. Take a Lumbung snapshot by hand before a risky change:

```bash
lumbung --url http://127.0.0.1:4805 snapshot create --db vorneo-wa --label before-<what>
```

To check a snapshot, or to rebuild after a normalizer fix, replay its `raw_events` into an
empty database and compare. A Lumbung branch always starts as a copy, so the target is a
local file: restore the snapshot into a branch, export it, and replay file to file from a
dev checkout of wa-hub. Replay refuses `lumbung:main`, where ingest writes:

```bash
lumbung --url http://127.0.0.1:4805 snapshot restore <snapshot id> --db vorneo-wa --into snap-check
lumbung --url http://127.0.0.1:4805 export --db vorneo-wa --branch snap-check -o /tmp/snap-check.db
ACCOUNT_ID=vorneo go -C apps/server run ./cmd/wa-hub replay /tmp/snap-check.db /tmp/replay-check.db
```

Replay only knows the `wm.*` events the Go ingest writes. Rows Baileys wrote stay in the
database but can't be replayed, and replay reports how many it skipped.

A normalizer fix only reaches new messages, since a stored row is never inserted again.
To fix rows it used to store as `unsupported` (album photos before the normalizer
unwrapped them, for example), run `renormalize` in place. It reads each one again from
its raw event, sets the type and body it reads as now, and adds its media row, which the
ingest's download queue picks up. Without `--apply` it only reports. Take a snapshot
first:

```bash
lumbung --url http://127.0.0.1:4805 snapshot create --db vorneo-wa --label before-renormalize
docker compose run --rm --no-deps --entrypoint /wa-hub -e ACCOUNT_ID=vorneo app renormalize lumbung:main
docker compose run --rm --no-deps --entrypoint /wa-hub -e ACCOUNT_ID=vorneo app renormalize lumbung:main --apply
```

The pairing lives only in the account's volume. After losing it, pair again (step 5);
history comes back through the phone's sync and the paced backfill.

## 9. Rollback

A deploy that fails its healthcheck is rolled back by `deploy.sh`. For a bug found later:

```bash
cd ~/selfhost/wa-hub
docker tag wa-hub:prev wa-hub:latest
docker compose up -d --no-build --wait app
```

Then `git revert` the bad commit and push, or the next deploy brings it back.

After a migration ran, rolling back is not safe: the old code refuses a schema newer than
it knows, so both processes fail to open the database. Recover from the deploy's snapshot
instead (`pre-deploy-<time>` in `snapshot list`), restored into a branch and checked
before you promote it.

## 10. Adding an account

### From the dashboard (default)

1. Press **Tambah nomor**, give it a label, and save. The account exists at once, with media
   on demand (video skipped), groups on and sending on.
2. Pair it on its Status page (step 5). `ingest-added` starts its socket within about 5
   seconds of the save, and takes the pairing request when it parks.

Nothing to commit, no secret and no deploy. The account goes in
`/data/accounts.added.json` in the `wa-hub_app-data` volume, and its archive, media and
pairing in `/data/<id>/` beside it, not in Lumbung (ADR 0010). Its socket runs as a child
process of `ingest-added`, so its log lines carry `[<id>]`:

```bash
docker compose logs --tail 100 ingest-added
```

Removing it from the dashboard stops its socket within about 5 seconds and keeps
`/data/<id>/`. Adding the same id again brings it back, pairing included. Accounts in
`accounts.json` can't be removed from the dashboard.

### In accounts.json, for an account that needs Lumbung

1. Add it to `accounts.json` (id, label, and `database`/`bucket` if not `wa-<id>`).
2. `pnpm compose` and commit `accounts.json` and `compose.yaml` together.
   `pnpm test` fails if `compose.yaml` is stale.
3. On the mini: step 1 (database, bucket, token) and step 2 (its `lumbung-token-<id>`).
4. Deploy, then pair it (step 5).

An id can't be in both files: the app and every ingest refuse to start.

## Everyday

```bash
cd ~/selfhost/wa-hub
docker compose ps
docker compose logs --tail 100 ingest-vorneo   # or app; never -f in an agent shell
docker compose restart app                     # the API; the sockets stay up
```

| Symptom | Cause and fix |
|---|---|
| Status: parked, needs re-pairing | Runbook 6. |
| Status: no heartbeat for 15 minutes | That ingest crashed or hangs. `docker compose logs ingest-<id>`, then `docker compose restart ingest-<id>`. |
| Media stays downloading | The account's Lumbung token is missing or lacks the bucket grant. The ingest logs the object PUT's status. |
| Everything fails, logs show `connection refused` on `host.docker.internal:4805` | Lumbung is down. `docker compose ps` in `~/selfhost/lumbung`. |
| `/v1` answers 503 | `tokens.json` is missing or unreadable. Step 2. |
| `/app/api` answers 503 | The `ACCESS_*` settings are missing. Step 2. |
| Failed events > 0 on the status page | A payload the normalizer couldn't apply. Fix it, then replay into a fresh branch (runbook 8) and check it. |
