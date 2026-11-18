# 0002: One Lumbung database and bucket per account

Date: 2026-11-18. Status: accepted.

## Context

wa-hub holds more than one WhatsApp account. The vorneo account is business data a client app reads. The personal account is private and must never be reachable by that client. `raw_events` has no `account_id` column, and Lumbung grants tokens per database and per bucket, not per row.

## Decision

Each account gets its own Lumbung database and bucket, named `wa-<account>`. The vorneo account keeps the database and bucket `vorneo-wa` it already writes to, so cutover moves no rows. The account config maps each id to its database and bucket names.

Without `LUMBUNG_URL` (dev and tests) each account gets its own folder under `DATA_DIR/<account>/`, holding `inbox.db` and `media-store/`.

## Consequences

A Lumbung token, a backup, a restore and a wipe each touch one account. A bug in a query can't leak another account's rows, because they are in another database. Cross-account views (the dashboard's account switcher) open one connection per account. Every account's schema migrates on its own.
