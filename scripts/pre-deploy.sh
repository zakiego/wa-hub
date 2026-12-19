#!/usr/bin/env bash
# zaki-selfhost's deploy.sh runs this after the pull and before the build, and stops
# the deploy when it fails. For every account kept in Lumbung, as the running app's
# hub.db lists them (ADR 0012), it takes a Lumbung snapshot of the account's database
# (main branch), labelled pre-deploy-<UTC time>,
# with that account's own token from ~/.secrets/wa-hub/. A new migration never runs
# without one. Recover with `lumbung snapshot restore <id> --db <db> --into <branch>`
# (docs/deploy.md, runbook 9).
#
# A snapshot is a full copy of the database and Lumbung never removes manual ones, so:
# - when the database's PRAGMA user_version already equals the checkout's migration
#   count, this deploy runs no migration and no snapshot is taken;
# - after a snapshot, only the newest $KEEP pre-deploy-* snapshots of that database are
#   kept. Deleting needs admin on the database: the optional lumbung-admin-token file
#   is used when present, else the account's token. A refused delete only warns.
set -euo pipefail

cd "$(dirname "$0")/.."

lumbung="${LUMBUNG_LOCAL_URL:-http://127.0.0.1:4805}"
secrets="${WA_HUB_SECRETS:-$HOME/.secrets/wa-hub}"
label="pre-deploy-$(date -u +%Y%m%dT%H%M%SZ)"
KEEP=3

command -v jq >/dev/null || { echo "pre-deploy: jq not found" >&2; exit 1; }

# One line per account kept in Lumbung: id and database. The accounts live in hub.db
# in the app's volume, so the running app lists them. This runs before the build, so
# the app is still the last deploy.
if [ -z "$(docker compose ps -q app 2>/dev/null)" ]; then
  echo "pre-deploy: the app isn't running (a first deploy), no snapshot to take"
  exit 0
fi
if ! accounts=$(docker compose exec -T app /wa-hub accounts list --lumbung 2>/dev/null); then
  # The deploy before ADR 0012 had no `accounts` command; its image still holds the
  # old /accounts.json. Remove this after the first deploy of ADR 0012.
  old=$(mktemp -d)
  if ! docker compose cp app:/accounts.json "$old/accounts.json" >/dev/null 2>&1; then
    echo "pre-deploy: could not list the accounts from the running app" >&2
    rm -rf "$old"
    exit 1
  fi
  accounts=$(jq -r '.accounts[] | "\(.id) \(.database // ("wa-" + .id))"' "$old/accounts.json")
  rm -rf "$old"
fi
# Accounts kept in local files live in the app's volume, not Lumbung (ADR 0010).
[ -n "$accounts" ] || { echo "pre-deploy: no account is kept in Lumbung, no snapshot to take"; exit 0; }

# The checkout's migration count: each migration opens with a line that is a lone tab
# and "{" (internal/schema's TestMigrationLinesForPreDeploy keeps that true).
migrations=$(grep -c $'^\t{$' apps/server/internal/schema/schema.go || true)
[ "$migrations" -gt 0 ] || { echo "pre-deploy: no migrations found in apps/server/internal/schema/schema.go" >&2; exit 1; }

# user_version prints the database's PRAGMA user_version, or nothing when it can't
# be read (then a snapshot is taken anyway).
user_version() {
  local database=$1 token=$2
  curl -sS --max-time 30 -X POST "$lumbung/libsql/$database/main/v2/pipeline" \
    -H "Authorization: Bearer $token" \
    -H "Content-Type: application/json" \
    -d '{"baton":null,"requests":[{"type":"execute","stmt":{"sql":"PRAGMA user_version"}},{"type":"close"}]}' \
    2>/dev/null | jq -r '.results[0].response.result.rows[0][0].value // empty' 2>/dev/null || true
}

# prune deletes the database's pre-deploy-* snapshots beyond the newest $KEEP.
prune() {
  local id=$1 database=$2 token=$3 del_token=$3 out code snap
  if [ -r "$secrets/lumbung-admin-token" ]; then
    del_token=$(cat "$secrets/lumbung-admin-token")
  fi
  out=$(mktemp)
  code=$(curl -sS --max-time 30 -o "$out" -w '%{http_code}' \
    "$lumbung/v1/databases/$database/branches/main/snapshots?limit=200" \
    -H "Authorization: Bearer $token") || code=000
  if [ "$code" != "200" ]; then
    echo "pre-deploy: $id: could not list snapshots of $database (HTTP $code); old ones kept" >&2
    rm -f "$out"
    return 0
  fi
  # The list is newest first.
  for snap in $(jq -r --argjson keep "$KEEP" \
    '[.data[] | select(.kind == "manual" and (.label | startswith("pre-deploy-")))] | .[$keep:][] | .id' "$out"); do
    code=$(curl -sS --max-time 30 -o /dev/null -w '%{http_code}' -X DELETE \
      "$lumbung/v1/databases/$database/snapshots/$snap" \
      -H "Authorization: Bearer $del_token") || code=000
    if [ "$code" != "204" ]; then
      echo "pre-deploy: $id: could not remove old snapshot $snap of $database (HTTP $code); it needs admin on the database (docs/deploy.md, step 2)" >&2
      break
    fi
    echo "pre-deploy: $id: removed old snapshot $snap of $database"
  done
  rm -f "$out"
}

while read -r id database; do
  token_file="$secrets/lumbung-token-$id"
  if [ ! -r "$token_file" ]; then
    echo "pre-deploy: $token_file not found" >&2
    exit 1
  fi
  token=$(cat "$token_file")
  have=$(user_version "$database" "$token")
  if [ "$have" = "$migrations" ]; then
    echo "pre-deploy: $id: $database is at migration $have, the checkout's last; no snapshot"
    continue
  fi
  body=$(jq -cn --arg label "$label" '{label: $label}')
  out=$(mktemp)
  code=$(curl -sS -o "$out" -w '%{http_code}' -X POST \
    "$lumbung/v1/databases/$database/branches/main/snapshots" \
    -H "Authorization: Bearer $token" \
    -H "Content-Type: application/json" \
    -H "Idempotency-Key: $label-$id" \
    -d "$body") || code=000
  if [ "$code" != "201" ]; then
    echo "pre-deploy: snapshot of $database for $id failed (HTTP $code): $(head -c 500 "$out")" >&2
    rm -f "$out"
    exit 1
  fi
  echo "pre-deploy: $id: snapshot $(jq -r .id "$out") of $database ($label; at migration ${have:-unknown}, checkout has $migrations)"
  rm -f "$out"
  prune "$id" "$database" "$token"
done <<<"$accounts"
