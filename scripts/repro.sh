#!/usr/bin/env bash
# Build both binaries twice, into two fresh folders, with the Dockerfile's flags,
# and compare their sha256. Matching pairs mean an unchanged ingest binary gives an
# unchanged image layer, so an app-only deploy leaves the WhatsApp socket up.
set -euo pipefail

cd "$(dirname "$0")/../apps/server"
a=$(mktemp -d)
b=$(mktemp -d)
trap 'rm -rf "$a" "$b"' EXIT

build() {
  CGO_ENABLED=0 go build -trimpath -buildvcs=false -ldflags="-s -w -buildid=" -o "$1/" ./cmd/wa-hub ./cmd/wa-hub-ingest
}

build "$a"
build "$b"

status=0
for bin in wa-hub wa-hub-ingest; do
  sa=$(shasum -a 256 "$a/$bin" | cut -d' ' -f1)
  sb=$(shasum -a 256 "$b/$bin" | cut -d' ' -f1)
  if [ "$sa" = "$sb" ]; then
    echo "match  $bin $sa"
  else
    echo "DIFFER $bin $sa $sb"
    status=1
  fi
done
exit "$status"
