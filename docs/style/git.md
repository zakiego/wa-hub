# Git, pull requests and releases

How changes are named, reviewed and shipped. The same file ships in the maintainer's other projects, so change it in all of them or not at all. Paths and commands that only apply here are in `AGENTS.md` under "Versions and changelog".

## Branches

- Branch from `origin/main`, and open the PR against `main`.
- Name it `type/short-name`: `fix/snooze-time-zone`, `docs/install-page`. The type is a commit type from the list below.
- Release branches are `release/vX.Y.Z` and only the release script makes them.
- Never force push. A mistake gets a new commit.

## Commits

[Conventional Commits](https://www.conventionalcommits.org): `type(scope): description`.

- Types: `feat`, `fix`, `docs`, `style`, `refactor`, `perf`, `test`, `build`, `ci`, `chore`, `revert`.
- The scope is the app or the area the change touches: `server`, `app`, `site`, or something narrower.
- The description is imperative and lowercase with no period: `fix(reminders): keep the snooze time zone`.
- A breaking change gets `!` after the scope, or a `BREAKING CHANGE:` footer.
- One logical change per commit. The tests pass at every commit.

## Pull requests

- Open it as a draft. The title is the main commit's subject.
- The body follows `.github/pull_request_template.md`: a `TL;DR:` line, then "What changed", "How I checked" and "Changelog".
- "How I checked" lists the commands that ran and what they printed. A visible change adds before and after screenshots.
- One line per paragraph and per list item. GitHub turns a single newline into a line break.

## Changelog

The changelog is a page in the docs. `AGENTS.md` has its path.

- A PR that changes what someone running the product will notice adds one entry under `## Unreleased`, in the same PR. Refactors, tests and internal tooling don't.
- The entry goes under a category heading. The categories and their order are `CATEGORIES` in the changelog checker. `### Breaking` comes first and holds what to do on upgrade.
- The entry starts with its type: `Added: `, `Changed: ` or `Fixed: `. Breaking entries have no type.
- One sentence of about 15 words, never over 30. Say what the reader will notice, not how it works.
- It ends with its PR link once the PR is open: `([#123](https://github.com/<owner>/<repo>/pull/123))`.
- Never write a version heading by hand, and never bump the version in a feature PR.

```md
## Unreleased

### API

- Fixed: A request with an empty body gets a 400 with a readable message. ([#151](https://github.com/<owner>/<repo>/pull/151))
```

## Versions and releases

- [Semantic versioning](https://semver.org). The version lives only in `"version"` in the root `package.json`, and stays `0.0.0` until the first release, which is `0.1.0`.
- While the version starts with `0.`, a minor adds features or changes behavior and a patch only fixes things. `1.0.0` is the first stable release, and only the maintainer calls it.
- A release is a PR: `node scripts/release.ts open <bump>` moves Unreleased under `## X.Y.Z (YYYY-MM-DD)`, bumps the version on `release/vX.Y.Z`, and pushes the branch. Merging that PR is the maintainer's yes.
- After the merge, `node scripts/release.ts tag-merged` puts the annotated tag `vX.Y.Z` on the merge commit, with the release notes as the tag message.
- A tag is never moved, reused or deleted. A broken release gets a new patch.
- `node scripts/release.ts check` fails when the changelog and the version disagree, when an entry has no category or type, when it runs past 30 words, or when a released entry has no PR link. CI runs it on every push.
