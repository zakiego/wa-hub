---
name: wa-hub-release
description: Release wa-hub. Tags the last merged release, picks the semver bump from the changelog, and opens a release PR. Merging that PR is the maintainer's yes. Use when a scheduled release run fires, or when asked to "release", "cut a release", "bump the version", "tag it" or "what version are we on".
---

# wa-hub release

The maintainer doesn't pick versions. This run opens a release PR when `## Unreleased` has something in it. The maintainer merges that PR when they want the release out, and the next run tags it. No CI job, no GitHub Release.

The version lives only in `"version"` in the root `package.json`. The changelog is `apps/site/content/docs/changelog.mdx`. `node scripts/release.ts check` fails when the two disagree. All mechanics go through `scripts/release.ts`, which runs on plain Node with no install.

PRs other than the release PR never bump the version, so parallel PRs can't fight over a number.

## Steps

1. Work in a throwaway worktree on a fresh origin/main, never the maintainer's checkout:
   ```bash
   git fetch origin --tags
   git worktree add --detach /tmp/wa-hub-release-$(date +%Y%m%d) origin/main
   cd /tmp/wa-hub-release-$(date +%Y%m%d)
   ```
2. Tag a release PR that merged since the last run. It finds the first-parent commit on main that set each version without a tag, back to the newest tagged one, and pushes `vX.Y.Z` for each. It's a no-op when the current version is tagged or there's no release yet.
   ```bash
   node scripts/release.ts tag-merged
   ```
3. Ask what the notes call for:
   ```bash
   node scripts/release.ts suggest
   ```
   `nothing to release`: go to step 7.
4. Check the suggestion against the notes:

   | Unreleased has | 0.x | >= 1.0 |
   | --- | --- | --- |
   | only `Fixed:` entries | patch | patch |
   | any `Added:` or `Changed:` entry | minor | minor |
   | any `### Breaking` | minor | major |

   The first release is always `0.1.0`. `1.0.0` happens only when the maintainer says so. Never open it on your own. If an entry has the wrong type, go with the script's bump and say so in the PR body. Don't fix entries in a release run.
5. Check for an open release PR:
   ```bash
   gh pr list --state open --json number,headRefName,url -q '.[] | select(.headRefName | startswith("release/v"))'
   git fetch origin <headRefName> && git rev-parse FETCH_HEAD^1 origin/main
   ```
   - The release commit's parent is still origin/main (both shas match) and its version matches the suggestion: nothing changed, keep it. Go to step 7.
   - Otherwise it's stale. Close it without a comment: `gh pr close <n> --delete-branch`.
6. Cut the release on `release/vX.Y.Z`, push it, open the PR:
   ```bash
   node scripts/release.ts open minor        # or patch, major, or an exact 0.9.0
   node scripts/release.ts notes             # the lines for the body
   gh pr create --draft --base main --assignee zakiego --label enhancement \
     --title "chore(release): vX.Y.Z" --body-file /tmp/wa-hub-release-pr.md
   ```
   Use label `bug` when the release only has `Fixed:` entries. Body (one line per paragraph):
   ```md
   TL;DR: Release X.Y.Z (<bump>, <counts, e.g. 2 Added, 1 Fixed>). Merge it to ship; the next release run tags vX.Y.Z.

   ## What changed
   <output of `node scripts/release.ts notes`>

   ## How I checked
   - `node scripts/release.ts check` passes on the branch

   ## Changelog
   This PR is the release.
   ```
   The date in the heading defaults to today in Asia/Makassar.
7. Clean up and report in one line: what got tagged, the PR link, or "nothing to release".
   ```bash
   cd - && git worktree remove /tmp/wa-hub-release-$(date +%Y%m%d)
   ```

Being asked to run this covers pushing `release/v*` branches, opening and closing release PRs, and pushing `vX.Y.Z` tags. It doesn't cover merging the PR, a GitHub Release, or any other post.

## When it goes wrong

- `HEAD isn't origin/main`: main moved or you're on a branch. Redo step 1.
- `entry doesn't end with its PR link`: an Unreleased line has no PR link. Find its PR with `git log origin/main -S '<a phrase from the line>'` on the changelog file, open a `docs(changelog): link missing PRs` PR that adds the links, and report it. Don't cut the release in that run.
- `release/vX.Y.Z already exists on origin`: a PR from an earlier run is still open. Step 5 decides whether to keep or close it.
- `couldn't find the commit on origin/main that set X.Y.Z`: someone bumped the version outside a release PR. Stop and tell the maintainer.
- The tag push failed after tagging: `git push origin vX.Y.Z`.
- Never reuse, move or delete a tag, and never force push. A broken release gets a new patch.

## Rules

- Never put a release heading above `## Unreleased`, and never edit an old release's notes except to fix a typo.
- Heading shape is exact: `## 0.2.0 (2026-11-20)`. The check rejects `## v0.2.0`, `## 0.2.0 - 2026-11-20` and friends.
- Merging to main deploys the maintainer's own instance through a webhook, so merging the release PR ships it there too. A tag only names the release.
