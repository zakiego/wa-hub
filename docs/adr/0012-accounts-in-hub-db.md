# 0012: Accounts in hub.db

Date: 2026-12-19. Status: accepted. Supersedes 0003 (one container per account) and changes 0010 (where added accounts live). Builds on 0002 and 0005.

## Context

Accounts lived in two files. `accounts.json` sat in the repo, was copied into both images at build time, and generated `compose.yaml` with one ingest container per account. `DATA_DIR/accounts.added.json` held the accounts made from the dashboard, run by one supervisor container. Changing a policy, or adding a Lumbung account, took a file edit, `pnpm compose`, a commit and a redeploy. Two sources also meant two kinds of account: the page could remove one kind and not the other, and nothing could change a label or policy without a redeploy.

## Decision

Every account is a row in the `accounts` table of `DATA_DIR/hub.db`, the app's own database. `accounts.json` and `accounts.added.json` are gone.

- A row holds the id, label, policy (JSON, the 0005 shape), and where the archive lives: `lumbung` with its database and bucket, or local files under `DATA_DIR/<id>/` (0002's dev layout, as 0010 used for added accounts).
- Removing an account sets `removed_at`. The row and the data stay, so adding the same id again brings the account back in the same place. A slug made from a label never lands on a removed id.
- The dashboard adds, removes and edits accounts: `POST /app/api/accounts`, `DELETE /app/api/accounts/{id}`, and `GET|PATCH /app/api/accounts/{id}/settings` for the label and the whole policy. Where an archive lives never changes from the page.
- The app reads hub.db again every 5 s, so a change made outside it (`wa-hub accounts import`) shows up without a restart.
- `wa-hub accounts import <file|->` moves a file of the old `accounts.json` shape in once, kept in Lumbung unless `--local`. `wa-hub accounts list [--lumbung]` prints them; `scripts/pre-deploy.sh` reads that to know which Lumbung databases to snapshot. The app moves `accounts.added.json` in by itself at boot and renames it to `accounts.added.json.imported`.

One `ingest` container runs every account, the 0010 supervisor with no `ACCOUNT_ID`. Every 5 s it reads hub.db and keeps one child process per account. A child reads its account once, so the supervisor restarts a child whose row changed. Each child keeps its pairing at `DATA_DIR/<id>/whatsmeow.db` in the shared `app-data` volume.

`compose.yaml` is a plain file again: `app` and `ingest`. A Lumbung account still needs its `lumbung-token-<id>` secret listed there, on both services.

## Consequences

Adding, removing or changing a number is a page and no redeploy. A policy change restarts only that number's socket.

The isolation 0003 gave per container is per process now for every account, as 0010 already had for added ones: they share one memory limit and one restart policy, and a deploy that changes the ingest image restarts every socket together. Pairing from the shell with `WA_PAIR_NUMBER_<ID>` is gone; the dashboard pairs.

hub.db is now what the whole install hangs on. It's in the `wa-hub_app-data` volume, which already held `oauth.db`, the API keys and the local archives, so that volume's backup covers it.

Moving an install from the files is a one-time runbook (`docs/deploy.md`): copy each account's `whatsmeow.db` from its old volume into `app-data`, then import the old `accounts.json`.
