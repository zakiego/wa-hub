# 0001: Repo and stack

Date: 2026-11-18. Status: superseded by 0007 for the backend (the dashboard stack stands).

## Context

wa-hub starts as a lift of `apps/vorneo/wa-inbox` from `zakiego/kalimantan-sites-group` (source commit `d399b6da`). That code already runs the live Vorneo number on the Mac mini: Node 24 runs its TypeScript directly, Hono serves the API, Baileys holds the socket and `@libsql/client` talks to Lumbung. It lives in a repo about websites, and a second account (Zaki's personal number) doesn't belong there.

## Decision

A private repo, `zakiego/wa-hub`. Node 24, plain TypeScript run by type stripping (no build step for the server), Hono, Baileys, `@libsql/client`, pnpm. The pnpm and Node versions are what the machine printed on 2026-11-18 (`pnpm@12.8.1`, Node `v24.16.0`), not remembered ones.

No monorepo tooling. The dashboard (phase 5) is a Vite build inside the same package, under `web/`, whose output Hono serves. A second package is added only if the dashboard's dependencies can't share one lockfile with the server.

## Consequences

The server image stays small: production installs only what the containers run. The dashboard's dev dependencies are build-time only and are dropped from the final image. History before the lift stays in kalimantan-sites-group; the first commit names the source commit.
