# Code style

The rules every change follows, whatever the language. The same file ships in the maintainer's other projects, so change it in all of them or not at all. Rules that only apply here (the language toolchain, the contracts between packages) are in `AGENTS.md`.

## Language and names

- English for identifiers, file and folder names, comments, log and error messages, API fields and database columns.
- Name a thing for what it holds or does: `propertyPrice`, not `data2`. No abbreviations a new reader would have to look up.
- TypeScript and CSS files are kebab-case (`hero-stage.tsx`). React components are PascalCase. Go packages are one short lowercase word.
- A test sits next to the code it tests and takes its name (`changelog.ts`, `changelog.test.ts`; `queue.go`, `queue_test.go`).

## Formatting

- Go: `gofmt` and `go vet` are clean. Standard library first.
- TypeScript: strict, ESM, and `tsc --noEmit` is clean. Match the file you're in: its quotes, its semicolons, its import order.
- Shell: `set -euo pipefail`, quoted variables, and a comment at the top that says what the script does and how to run it.

## Changes

- One logical change per commit, and the tests pass at every commit.
- Behavior changes come with a test. A fix starts with the test that fails.
- A golden file is frozen. A change that alters behavior on purpose updates the golden in the same commit and says so.
- A generated file is never edited by hand. Change its source and run the generator.
- A database migration that has shipped is never edited or renamed. Add a new one.

## Versions and dependencies

- Never type a tool or package version from memory. Use what the tool prints (`node --version`, `pnpm --version`, `go version`), and add a dependency with the package manager so it resolves the current one.
- A new runtime dependency needs a reason in the PR. Prefer the standard library and what the repo already has.
- A repo pinned to an older tool version stays pinned. Upgrading is its own PR.

## Site

- The landing page and the docs are one app, `apps/site`: Next.js with Fumadocs, built as a static export. The landing page is `app/(home)`, and the docs are `app/docs` with their pages in `content/docs`.
- No second framework, no separate docs app and no other docs engine.
- `next`, `react`, `fumadocs-core`, `fumadocs-mdx` and `fumadocs-ui` (as `npm:@fumadocs/base-ui`) are pinned to exact versions, the same in every project. A bump to one project's site goes to all of them.

## Safety

- Secrets come from the environment and are never logged, committed or returned to a client unmasked.
- Test data is made up. No real names, emails, phone numbers or content.
- Anything unclassified fails closed: an unknown tool is treated as destructive, an unknown token as no access.

## Comments

- Say why, or name the rule or document the code follows. The code already says what.
- Keep a comment true. When the code changes, the comment changes in the same commit.
