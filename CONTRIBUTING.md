# Contributing

Thanks for looking. wa-hub is a personal project with one maintainer, so small, focused pull requests get reviewed fastest. For anything bigger than a bug fix, open an issue first so we can agree on the approach.

## Setup

See [Development](README.md#development) in the README. In short: Go (the version in `apps/server/go.mod`), Node 24 and pnpm 12.8.1 (the version in `packageManager`). `pnpm install` at the root installs the dashboard and the site.

## Before you open a PR

```bash
pnpm typecheck                  # tsc over every workspace package, then gofmt and go vet
pnpm test                       # vitest, then go test ./...
pnpm build                      # the dashboard and the site, then go build ./...
bash scripts/check-style.sh
node scripts/release.ts check
```

CI runs the same checks. The REST contract tests compare against golden files in `apps/server/internal/httpapi/testdata/contract`. If your change alters a response on purpose, update the golden and say why in the PR.

## Conventions

- Commits, branches, pull requests and changelog entries follow [docs/style/git.md](docs/style/git.md). In short: [Conventional Commits](https://www.conventionalcommits.org), one logical change per commit, and a change someone running wa-hub would notice adds one line under `## Unreleased` in `apps/site/content/docs/changelog.mdx`.
- Text follows [docs/style/writing.md](docs/style/writing.md), code follows [docs/style/code.md](docs/style/code.md), and anything visible follows [docs/style/ui.md](docs/style/ui.md). `bash scripts/check-style.sh` checks the writing rules.
- Schema changes are new migrations at the end of `apps/server/internal/schema/schema.go`. Never edit a migration that has shipped.
- wa-hub reads everything and writes one thing to WhatsApp: a text a person asked it to send. `apps/server/internal/guard` fails the build if another write shows up. Don't loosen it.
- Don't put real names, phone numbers, chats or tokens in tests, fixtures or docs. Use placeholders that are plainly made up, like `6280000000101`.

`AGENTS.md` has the full set of conventions.

## Security

Found a vulnerability? Don't open an issue or a pull request. Follow [SECURITY.md](SECURITY.md).

## Code of conduct

Taking part means following the [code of conduct](CODE_OF_CONDUCT.md).

## License

By contributing, you agree your work is released under the [MIT License](LICENSE).
