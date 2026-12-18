# syntax=docker/dockerfile:1
# One Dockerfile, two images: `--target app` (REST, MCP and the dashboard) and
# `--target ingest` (one WhatsApp socket per container, ADR 0003). Go builds are
# reproducible with -trimpath and no build id or version stamp, so a change that
# only touches the app gives a byte-identical ingest binary, an unchanged image
# layer, and compose leaves the WhatsApp socket running (ADR 0007).
# scripts/repro.sh checks that on the host.

# The dashboard. Node exists only in this stage.
FROM node:26-alpine AS web
ENV PNPM_HOME=/pnpm PATH=/pnpm:$PATH COREPACK_ENABLE_DOWNLOAD_PROMPT=0
# Node 25 and later no longer ship corepack, so install it from npm first.
RUN npm install -g corepack@0.37.0 && corepack enable
WORKDIR /src
# Every workspace manifest, so the shared lockfile matches. Only the dashboard's
# own dependencies are installed.
COPY package.json pnpm-lock.yaml pnpm-workspace.yaml ./
COPY apps/app/package.json ./apps/app/
RUN --mount=type=cache,id=pnpm,target=/pnpm/store pnpm install --frozen-lockfile --ignore-scripts --filter @wa-hub/app
COPY apps/app ./apps/app
RUN pnpm --filter @wa-hub/app build

# Both binaries. The tag is the go line in apps/server/go.mod, so no toolchain download.
FROM golang:1.27.4-alpine AS build
WORKDIR /src
COPY apps/server/go.mod apps/server/go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY apps/server/cmd ./cmd
COPY apps/server/internal ./internal
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -trimpath -buildvcs=false -ldflags="-s -w -buildid=" -o /out/ ./cmd/wa-hub ./cmd/wa-hub-ingest \
 && touch -t 197001010000.00 /out/wa-hub /out/wa-hub-ingest \
 && mkdir -p /out/data && chown 65532:65532 /out/data

# The app: every account, read side. No shell in the image.
FROM scratch AS app
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=build /out/wa-hub /wa-hub
COPY accounts.json /accounts.json
COPY --from=web /src/apps/app/dist /web
COPY --from=build --chown=65532:65532 /out/data /data
ENV WA_HUB_ACCOUNTS=/accounts.json WA_HUB_WEB_DIR=/web DATA_DIR=/data PORT=3000 HOST=0.0.0.0
USER 65532:65532
EXPOSE 3000
ENTRYPOINT ["/wa-hub"]

# One ingest per account, picked by ACCOUNT_ID. /data holds whatsmeow.db.
FROM scratch AS ingest
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=build /out/wa-hub-ingest /wa-hub-ingest
COPY accounts.json /accounts.json
COPY --from=build --chown=65532:65532 /out/data /data
ENV WA_HUB_ACCOUNTS=/accounts.json DATA_DIR=/data
USER 65532:65532
ENTRYPOINT ["/wa-hub-ingest"]
