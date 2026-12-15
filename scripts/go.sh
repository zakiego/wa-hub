#!/usr/bin/env bash
# The Go half of the root `pnpm typecheck`, `pnpm test` and `pnpm build`.
# Each root script runs the workspace packages first (pnpm -r), then this, and
# fails if either side fails, so the commands a contributor runs before a PR
# cover apps/server too.
#
#   scripts/go.sh typecheck   gofmt (lists unformatted files) and go vet
#   scripts/go.sh test        go test ./...
#   scripts/go.sh build       go build ./...
#   scripts/go.sh run <args>  build cmd/wa-hub and run it from the repo root, where
#                             accounts.json, compose.yaml and data/ live (pnpm cli)
set -euo pipefail

root="$(cd "$(dirname "$0")/.." && pwd)"
cd "$root/apps/server"

if ! command -v go >/dev/null 2>&1; then
  echo "go.sh: Go isn't installed. apps/server/go.mod names the version." >&2
  exit 1
fi

case "${1:-}" in
  typecheck)
    unformatted=$(gofmt -l .)
    if [ -n "$unformatted" ]; then
      echo "go.sh: gofmt would change these files (run gofmt -w in apps/server):" >&2
      echo "$unformatted" >&2
      exit 1
    fi
    go vet ./...
    ;;
  test)
    go test ./...
    ;;
  build)
    go build ./...
    ;;
  run)
    # wa-hub reads accounts.json and writes compose.yaml and data/ in its
    # working directory, so it runs from the repo root, not apps/server.
    bin=$(mktemp -d)
    trap 'rm -rf "$bin"' EXIT
    go build -o "$bin/wa-hub" ./cmd/wa-hub
    cd "$root"
    "$bin/wa-hub" "${@:2}"
    ;;
  *)
    echo "usage: scripts/go.sh typecheck|test|build|run <args>" >&2
    exit 2
    ;;
esac
