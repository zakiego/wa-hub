---
name: wa-hub-pr
description: Open a pull request in zakiego/wa-hub the repo's way. Branches from origin/main, runs the checks for the packages touched, makes sure the changelog has the change, and opens a draft PR against main with a TL;DR-first body. Use when asked to "open a PR", "create a PR", "ship this", or "/pd" in the wa-hub repo. Overrides the generic github-create-pr skill here.
---

# wa-hub PR

## Before pushing

1. The branch is based on `origin/main`, and the PR targets `main`.
2. Commits are Conventional Commits, one logical change each, tests passing at every commit (`docs/style/git.md`). Scopes in use: the Go package or area (`ingest`, `store`, `accounts`, `api`, `mcp`, `advisor`, `deploy`), `app` for the dashboard, `site` for the landing page and docs. Breaking changes get `!`.
3. Run the checks from the repo root:
   ```bash
   pnpm typecheck                  # tsc over every workspace package, then gofmt and go vet
   pnpm test                       # vitest, then go test ./... (contract goldens included)
   pnpm build                      # the dashboard and the site, then go build ./...
   bash scripts/repro.sh           # both binaries build byte-identical twice
   bash scripts/check-style.sh
   ```
4. Changelog: if the change is user-visible, `## Unreleased` in `apps/site/content/docs/changelog.mdx` has its line (`wa-hub-changelog`), one short sentence. `node scripts/release.ts check` passes. Don't bump the version in the PR: that happens in the release PR (`wa-hub-release`).
5. Schema changed? Follow the Migrations section of `AGENTS.md`.
6. A Lumbung account added or removed? Its `lumbung-token-<id>` secret is listed in `compose.yaml` on both `app` and `ingest`.
- Visible change? You have before and after screenshots.
- No em dashes in code, comments, docs or the PR. English everywhere.

## Open it

- Draft, assigned to `zakiego`, labels picked from `gh label list`.
- Body through `--body-file`, never inline. No session links.
- Title is the main commit's subject, Conventional Commits style.

```bash
gh pr create --draft --base main --assignee zakiego --label <label> --title "<type(scope): subject>" --body-file /tmp/wa-hub-pr.md
```

Body shape (one line per paragraph, GitHub reflows them):

```md
TL;DR: <one or two sentences on what changes for someone running wa-hub>

## What changed
- <one line per logical change>

## How I checked
- <commands run and their result>
- <screenshots for visible changes>

## Changelog
<the Unreleased lines this PR adds, or "None: internal only">
```

Right after `gh pr create`, end the changelog line with the new PR's link (`([#N](https://github.com/zakiego/wa-hub/pull/N))`), commit it as `docs(changelog): link the PR` and push.

When the user asked for the PR, push and create it without showing a draft first, then send the link. Otherwise show the title and body and wait.
