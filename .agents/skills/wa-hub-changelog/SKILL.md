---
name: wa-hub-changelog
description: Add a wa-hub change to the Unreleased section of the docs changelog (apps/site/content/docs/changelog.mdx). Use whenever a branch changes something a person running wa-hub would notice (a feature, a fix, a behavior or config change, a migration) and before opening its PR, or when asked to "add a changelog entry", "update the changelog" or "note this in the changelog".
---

# wa-hub changelog entry

Every PR that changes what wa-hub does for the person running it adds its line to `## Unreleased` in `apps/site/content/docs/changelog.mdx`, in the same PR. The release skill (`wa-hub-release`) later moves that section under a version. Never write a version heading yourself, and never bump `package.json`.

## Does this PR need one?

Yes: features, fixes a user could hit, changed behavior or defaults, new or removed commands, API routes, settings, pages, anything that changes deploy or rollback (migrations included).

No: refactors with no visible effect, tests, internal tooling, typo fixes in code comments, agent skills. When unsure, add it. Cutting a line at release time is cheap; finding a missing one isn't.

## How to write it

1. Open the file and find `## Unreleased`. If its body is `Nothing yet.`, replace that line.
2. Put the line under the category it belongs to, creating the heading if needed. Headings go in this order, and only these exist (`CATEGORIES` in `apps/site/lib/changelog.ts`):
   - `### Breaking`: anything the person running it has to do on upgrade. Always first, entries have no type.
   - `### Memory`: facts, versions, extraction, people, dates.
   - `### Search`: search and Ask.
   - `### Connectors`: Gmail, feeds, the Claude Code hooks.
   - `### Dashboard`: the web dashboard at `/app`.
   - `### API`: REST, MCP, OAuth.
   - `### Self-hosting`: the Docker image, config and deploys.
   - `### Site`: the landing page and the docs.
3. Start the line with its type: `Added: `, `Changed: ` or `Fixed: `. Inside a category, keep Added, then Changed, then Fixed. The type picks the version bump (`node scripts/release.ts suggest` reads it), so mark it honestly: a new feature marked Fixed would ship as a quiet patch.
4. One line per change, kept short. One sentence of about 15 words, two short sentences at most, and never over 30 words (the check fails past that):
   - Say what they'll notice, not how it works.
   - The why, the limits and the edge cases go in the docs page and the PR body. The PR link takes the reader there.
   - Name the surface: the page, the command, the endpoint, the setting.
   - Breaking lines end with what to do on upgrade. Several steps go in a nested list under the line.
   - A migration gets "Adds a migration."
   - Plain English, no em dashes, no bold, no marketing words (`docs/style/writing.md`).
5. End the line with its PR link: `([#123](https://github.com/zakiego/wa-hub/pull/123))`. A change that took several PRs lists them. The number only exists once the PR is open, so open the PR first (`wa-hub-pr`), then add the link and push it as a follow-up commit (`docs(changelog): link the PR`).
6. Check it parses:
   ```bash
   node scripts/release.ts check
   ```
   An Unreleased line may wait for its link until the PR is open, but a release won't be cut without it.

## Example

```md
## Unreleased

### Search

- Fixed: Ask no longer cites a fact that a newer version has closed. ([#151](https://github.com/zakiego/wa-hub/pull/151))
```
