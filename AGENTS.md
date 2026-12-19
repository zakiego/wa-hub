# AGENTS.md

wa-hub: a self-hosted archive and inbox for several WhatsApp accounts, served over REST, MCP and a dashboard. `README.md` has setup and the rules the WhatsApp socket keeps, `docs/deploy.md` has deploying and the runbooks, `docs/adr/` has the decisions. Read the section you're working on before writing code.

## Layout

```
apps/server               Go: two binaries, wa-hub (REST, MCP, OAuth, the dashboard files)
                          and wa-hub-ingest (one WhatsApp socket per account)
apps/app                  the dashboard: Vite, React, ui-sdk and shadcn, served by the Go app under /app
apps/site                 the landing page and the docs (Next.js static export with Fumadocs), on Cloudflare Pages
apps/edge                 Cloudflare Worker on wa-hub.zakiego.com: app paths go to the server, the rest to the site
docs/                     the ADRs, deploy runbooks, the plan, the style docs, the site contract
scripts/                  go.sh, repro.sh, pre-deploy.sh, worktree setup and cleanup, the style check, the release script
compose.yaml               the two services, app and ingest, edited by hand
```

`README.md` (Development) lists what each `apps/server/internal` package does.

## Rules

### One write to WhatsApp

wa-hub reads everything and writes one thing: a plain text a person asked it to send, on an account whose policy allows it (ADR 0009). `internal/guard` fails the build if a whatsmeow client import shows up outside `internal/ingest/wasocket`, or a write method appears anywhere but the one text send there. Never loosen it, and never add read receipts, presence, typing or media sends.

### Binaries stay reproducible

The ingest binary must come out byte-identical when only the app changes, so a deploy doesn't restart any WhatsApp socket. `bash scripts/repro.sh` builds both binaries twice with the Dockerfile's flags and compares them. Don't add a version stamp, build id or VCS info to the Go build.

### Accounts live in hub.db

Every account is a row in the `accounts` table of `DATA_DIR/hub.db` (ADR 0012). There is no account file. `compose.yaml` is edited by hand: an account kept in Lumbung needs its `lumbung-token-<id>` secret listed there on both `app` and `ingest`.

### Fixtures use made-up data

Test phone numbers live in the `62800000xxxx` range. Never put a real name, number, chat or token in a test, fixture, doc or screenshot. Develop against `pnpm cli seed --worst`, never production data.

## Commands

CI (`.github/workflows/ci.yml`) runs these on every push and pull request. Run them before you push, from the repo root:

```bash
pnpm typecheck                  # tsc over every workspace package, then gofmt and go vet
pnpm test                       # vitest, then go test ./... (contract goldens included)
pnpm build                      # the dashboard and the site, then go build ./...
bash scripts/repro.sh           # both binaries build byte-identical twice
bash scripts/check-style.sh     # writing rules
node scripts/release.ts check   # changelog and version agree
node scripts/release.ts suggest # the bump Unreleased calls for
```

One Go package: `go test ./internal/store/` from `apps/server`.

Local dev, against seeded data:

```bash
pnpm cli seed --worst           # data/vorneo/inbox.db and media: 28 chats, 2,062 messages
pnpm dev:server                 # the app on 127.0.0.1:4829 with a dev identity
pnpm dev                        # the dashboard on http://127.0.0.1:5829/app/, proxies /app/api to 4829
pnpm site:dev                   # the landing page and docs
```

`pnpm cli <args>` builds `cmd/wa-hub` and runs it from the repo root, where `data/` lives.

The REST contract tests compare against goldens in `apps/server/internal/httpapi/testdata/contract`, recorded from the Node app this server replaced. A deliberate change to a response means updating the golden and saying why in the PR.

## Versions and changelog

- SemVer. The version lives only in the root `package.json` `"version"`. It is `0.0.0` until the first release, which is `0.1.0`.
- The changelog is `apps/site/content/docs/changelog.mdx` (https://wa-hub.zakiego.com/docs/changelog). Every user-visible PR adds one short line under `## Unreleased` in the same PR, ending with its PR link once the PR is open. `node scripts/release.ts check` fails when the changelog and the version disagree.
- A release is a PR from `release/vX.Y.Z`, opened with `node scripts/release.ts open <bump>`. Merging it is the maintainer's yes, and `node scripts/release.ts tag-merged` tags it after. Other PRs never bump the version. Never bump it by hand.
- `docs/style/git.md` has the full rules.

## Style

- `docs/style/writing.md`: every piece of text. `bash scripts/check-style.sh` checks it.
- `docs/style/code.md`: every code change.
- `docs/style/ui.md`: the public site's shared look.
- `docs/style/git.md`: branches, commits, pull requests, changelog entries and releases.
- `PRODUCT.md`, `DESIGN.md`, `docs/site-contract.md`: what is specific to this product.

In this repo:

- The product name is lowercase everywhere: wa-hub.
- Dashboard copy is Indonesian (Semua, Belum dibalas, Koneksi). Code, docs and the site stay English.
- New dashboard screens use shadcn components on the ui-sdk base (`components.json`, `apps/app/src/components/ui`). `DESIGN.md` has the decisions.
- WhatsApp is shown with its real logo, never a chat bubble icon.

## Skills

Repo workflows live in `.agents/skills/` (`.claude/skills` links there). Use them instead of improvising:

- `wa-hub-changelog`: add an Unreleased entry for a user-visible change.
- `wa-hub-release`: tag the merged release, open the next release PR.
- `wa-hub-pr`: checks and conventions before opening a PR against `main`.

## Worktrees

```bash
bash scripts/setup-worktree.sh   # copy .env* from the main checkout, install with the pinned pnpm
bash scripts/clean-worktree.sh   # delete node_modules and build output (linked worktrees only)
```

The T3 actions in `t3.json` need importing in Settings > Projects > Actions.

## Migrations

The archive's migrations are Go string lists in `apps/server/internal/schema/schema.go`, run once, in order, each in one transaction, with `PRAGMA user_version` counting how many ran.

1. Add the next entry at the end. Never edit one that has shipped. One statement per string, because Lumbung takes one per request.
2. Keep the entry's opening line a lone tab and `{`: `scripts/pre-deploy.sh` counts migrations that way, and `TestMigrationLinesForPreDeploy` checks it.
3. Update the Go code that reads and writes the table, and test it against a database at the schema before your migration.
4. Say "Adds a migration." in the changelog line. The deploy takes a snapshot of each account's database before a migration runs (`docs/deploy.md`, runbook 9).
