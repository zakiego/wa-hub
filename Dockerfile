# syntax=docker/dockerfile:1
# One Dockerfile, two images: `--target api` (wa-api) and `--target ingest`
# (wa-ingest). Each copies only its own folder plus src/shared, so a change to the
# API rebuilds an identical ingest image and compose leaves the WhatsApp socket
# running. No build step: Node 24 runs the TypeScript directly.
FROM node:24-alpine AS deps
ENV PNPM_HOME=/pnpm PATH=/pnpm:$PATH COREPACK_ENABLE_DOWNLOAD_PROMPT=0
RUN corepack enable
WORKDIR /app
COPY package.json pnpm-lock.yaml pnpm-workspace.yaml ./
RUN --mount=type=cache,id=pnpm,target=/pnpm/store pnpm install --frozen-lockfile --prod --ignore-scripts

FROM node:24-alpine AS base
WORKDIR /app
ENV NODE_ENV=production DATA_DIR=/data
# The volume mounts here; owned by node so a fresh named volume inherits it.
RUN mkdir /data && chown node:node /data
COPY --from=deps --chown=node:node /app/node_modules ./node_modules
COPY --chown=node:node package.json ./
COPY --chown=node:node src/shared ./src/shared
USER node

FROM base AS api
COPY --chown=node:node src/api ./src/api
COPY --chown=node:node src/mcp ./src/mcp
ENV PORT=3000 HOST=0.0.0.0
EXPOSE 3000
CMD ["node", "src/api/main.ts"]

FROM base AS ingest
COPY --chown=node:node src/ingest ./src/ingest
CMD ["node", "src/ingest/main.ts"]
