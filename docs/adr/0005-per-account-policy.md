# 0005: Per-account policy

Date: 2026-11-18. Status: accepted.

## Context

vorneo's code hard-codes WITA, business hours 08:00 to 21:00, quiet hours 23:00 to 06:00, media downloaded at once, and groups stored. A personal number has far more group traffic and media, and no business hours.

## Decision

Each account in `accounts.json` carries its policy:

- `timezone` (IANA, default `Asia/Makassar`)
- `businessHours` (`{ open, close }`, default 8 and 21), used by the stats
- `quietHours` (`{ from, until }`, default 23 and 6), when the pace sends nothing
- `media`: `all` (download at once), `on-demand` (download when first read) or `none` (placeholder only)
- `groups`: `true` stores group chats, `false` drops their messages at ingest
- `transcription`: a language code for audio transcripts, or `null`

Defaults copy vorneo's current values. `personal` starts with media `on-demand` and groups on.

## Consequences

Every place that used WITA constants takes the account's policy. A new account needs only an id and a label; everything else defaults.

Update (2026-12-19): the policy now lives in the account's row in `hub.db`, not in `accounts.json`, and the dashboard edits it (0012). The shape is unchanged.
