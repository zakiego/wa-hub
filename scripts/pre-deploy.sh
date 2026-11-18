#!/usr/bin/env bash
# zaki-selfhost's deploy.sh runs this after the pull and before the build, and stops
# the deploy when it fails. For every account in accounts.json it takes a Lumbung
# snapshot of the account's database (main branch), labelled pre-deploy-<UTC time>,
# with that account's own token from ~/.secrets/wa-hub/. A new migration never runs
# without one. Recover with `lumbung snapshot restore <id> --db <db> --into <branch>`
# (docs/deploy.md, runbook 9).
set -euo pipefail

cd "$(dirname "$0")/.."

lumbung="${LUMBUNG_LOCAL_URL:-http://127.0.0.1:4805}"
secrets="${WA_HUB_SECRETS:-$HOME/.secrets/wa-hub}"
label="pre-deploy-$(date -u +%Y%m%dT%H%M%SZ)"

command -v jq >/dev/null || { echo "pre-deploy: jq not found" >&2; exit 1; }

# One line per account: id and database (default wa-<id>, as the registry says).
accounts=$(jq -r '.accounts[] | "\(.id) \(.database // ("wa-" + .id))"' accounts.json)
[ -n "$accounts" ] || { echo "pre-deploy: no accounts in accounts.json" >&2; exit 1; }

while read -r id database; do
  token_file="$secrets/lumbung-token-$id"
  if [ ! -r "$token_file" ]; then
    echo "pre-deploy: $token_file not found" >&2
    exit 1
  fi
  body=$(jq -cn --arg label "$label" '{label: $label}')
  out=$(mktemp)
  code=$(curl -sS -o "$out" -w '%{http_code}' -X POST \
    "$lumbung/v1/databases/$database/branches/main/snapshots" \
    -H "Authorization: Bearer $(cat "$token_file")" \
    -H "Content-Type: application/json" \
    -H "Idempotency-Key: $label-$id" \
    -d "$body") || code=000
  if [ "$code" != "201" ]; then
    echo "pre-deploy: snapshot of $database for $id failed (HTTP $code): $(head -c 500 "$out")" >&2
    rm -f "$out"
    exit 1
  fi
  echo "pre-deploy: $id: snapshot $(jq -r .id "$out") of $database ($label)"
  rm -f "$out"
done <<<"$accounts"
