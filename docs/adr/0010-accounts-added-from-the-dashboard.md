# 0010: Accounts added from the dashboard

Date: 2026-12-16. Status: accepted. Changes 0003 (how an account is added). Builds on 0002 and 0005.

## Context

Adding a number took an edit of `accounts.json`, a regenerated `compose.yaml`, a Lumbung database, bucket and token, a new secret file and a redeploy. Pairing already worked from the dashboard (`internal/pairing`), so making the account was the one step left that needed a shell. A self-hoster with no Lumbung should be able to start with no account at all and add the first one from the page.

## Decision

The dashboard makes accounts. `POST /app/api/accounts` takes a label (and an optional id and policy), opens the account's archive, writes it to a second registry file and serves it at once. `DELETE /app/api/accounts/{id}` takes it out again. Both are for the dashboard's signed-in person only, like pairing.

- The file is `DATA_DIR/accounts.added.json` (`WA_HUB_ADDED_ACCOUNTS` overrides), the same shape as `accounts.json`, written whole with a temp file and a rename. `accounts.Load` reads it after `accounts.json`. A clash of id, database or bucket between the two is an error at boot, and the endpoint never makes one.
- An added account always keeps its archive and media in plain files under `DATA_DIR/<id>/`, even with `LUMBUNG_URL` set: nobody made a Lumbung database or token for it. That is 0002's dev layout, used in production for these accounts.
- Defaults for an added account: media `on-demand` with video skipped, groups on, sending on. The body can change those and the timezone. Everything else is 0005's default.
- The id comes from the label (`Toko Banjar` becomes `toko-banjar`, then `toko-banjar-2`). A slug never lands on an id whose folder is still on disk, since that archive and pairing belong to an account removed earlier. Naming the id on purpose brings that account back.
- Removing keeps the data on disk. Accounts in `accounts.json` can't be removed from the page.
- The registry may be empty, so a fresh install starts with none.

One container runs every added account's socket: `ingest-added`, the ingest image with `ACCOUNT_ID=added`. It's a supervisor. Every 5 s it reads the added file and keeps one child process per account, each the same binary with `ACCOUNT_ID=<id>`. A child that dies starts again after 1 s, then 2 s, 4 s and so on up to 60 s. A child whose account was removed gets SIGTERM, then SIGKILL after 20 s. It shares the app's volume, so a child's archive is the file the app reads, and its pairing is `DATA_DIR/<id>/whatsmeow.db` beside it.

`compose.yaml` gets the one `ingest-added` service. Adding an account from the dashboard never changes `compose.yaml`, and the services generated from `accounts.json` are byte for byte what they were.

## Consequences

Adding a number is a form and a pairing code. No redeploy, no secret file.

One socket per process still holds, so a crash, a park or a logout stays with its own number. The isolation 0003 gave at the container level is now at the process level for added accounts: they share one memory limit (1 GB) and one restart policy, and a deploy that changes the ingest image restarts all of them together.

Added accounts aren't in Lumbung, so Lumbung's snapshots and branches don't cover them, and the pre-deploy snapshot before a migration skips them. Their backup is the `wa-hub_app-data` volume, which already holds `oauth.db` and `hub.db`.

`accounts.json` stays for accounts that need Lumbung, such as one a client app reads directly.

Update (2026-12-19): changed by 0012. `accounts.added.json` and `ingest-added` are gone. Every account is a row in `hub.db`, the dashboard can remove any of them, and the app moves an old `accounts.added.json` in at boot.
