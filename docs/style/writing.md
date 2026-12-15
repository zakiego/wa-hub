# Writing style

How text is written in this repo: docs, the site, UI copy, code comments, commit messages, PR and issue text. The same file ships in the maintainer's other projects, so change it in all of them or not at all. Rules that only apply here are in `AGENTS.md` under "Style".

`scripts/check-style.sh` checks the rules marked (checked). CI runs it on every push and pull request.

## Language

- English for everything in the repo: identifiers, file names, comments, logs, error messages, commits, PRs, issues, docs.
- The one exception is content: copy that ships to people who read another language. The code around it stays English.

## Voice

Write like one engineer typing a message to another.

- Say the point in the first sentence. No preamble, no restating the question, no summary at the end.
- Use contractions: it's, don't, that's.
- Use plain words: "use", "fix", "big", "start", "show".
- One idea per sentence. Let sentences vary in length, and join ideas with "and", "but", "so" or "because" instead of stacking commas.
- Prefer a specific over a claim: "761 tests pass", not "thoroughly tested".
- Explain a term the first time it shows up, or swap it for a plain word.

## Punctuation

- No em dash, anywhere (checked). Use a comma, a colon, a period or parentheses.
- No en dash and no double hyphen as a sentence break (checked in prose). An en dash is only for a number range in a table or a stat.
- A hyphen in a compound word is fine: "self-hosted", "read-only".
- One "…" character, not three dots, in UI copy.

## Formatting

- No bold or italics for emphasis. If a sentence needs bold to land, rewrite the sentence. Bold is for the name of a control the reader has to find on screen.
- A message that needs two to four sentences gets no headers and no bullets.
- Lists are for things that are a list. Don't force three items where there are two.
- Code, commands, file names, flags and error strings go in code style, copied exactly.
- In Markdown that GitHub renders (PRs, issues, comments), one line per paragraph. Don't wrap at a column.

## Words to avoid

These read as filler, so the check rejects them in prose (checked): leverage, utilize, seamless, delve, streamline, robust, comprehensive, crucial, pivotal, foster, elevate.

Also avoid, by hand: "enhance", "harness" and "underscore" as verbs, "additionally", "furthermore", "moreover", "notably", "overall", "in summary", "it's worth noting".

Patterns to avoid:

- "Not just X, but Y" and "It's not X, it's Y".
- A two-part tagline ("Personal agent, self-hosted.").
- Praise for the reader or the question, and closing lines that offer more help.

## Headings and titles

- Sentence case. Two to eight words.
- No period at the end, even when the title is a full sentence (checked in Markdown).
- A headline is one plain sentence that says what the thing does, the way you'd tell a friend.

## Facts

- Every claim comes from the repo: the code, the README, the plan, the docs. A number is the code's own value or something that was measured, and the page says where it was measured.
- When a fact is missing, write `TODO` in its place and ask. Don't fill the gap.
- No invented customers, users, quotes, prices or numbers.

## Project status

- A project is experimental until the maintainer calls it beta. It says so in three places: a `> [!NOTE]` block in the README right under the links line, an "Experimental" tag above the landing page headline, and an info callout titled "Experimental" at the top of the docs overview.
- Keep the tone calm. Say it's still early and things may change between releases, then one plain line on what to be careful with in that product. No warning icons and no alarm words.
- The label comes off only when the maintainer calls the project beta, in the same PR on all three places.

## Private details

- No secrets, tokens, home directory paths, internal hostnames, IP addresses or machine names in code, docs, tests, fixtures or screenshots. Say "the Docker host" and "your tunnel".
- No real names, phone numbers, emails or message content in tests, fixtures or docs. Use placeholders that are plainly made up.

## Site and UI copy

- Keep it short. A card is a title of five words or fewer and one line. Cut a helper line before shortening it.
- A button says what it does: "Read the docs", "Get started", "Create API key".
- "→" marks a link inside the site, "↗" marks a link that leaves it, and " · " sits between meta items.
- A status is an icon and plain text. A pill is only for a real tag.
- Dates read "Nov 5, 2026" in an interface and `2026-11-05` in the changelog and in data.
- A third-party service shows its real logo, never a lookalike glyph.

## Docs pages

- A page answers one question and leads with the working example.
- Examples use real values that work against the quick start.
- A diagram is a drawn component with an icon on each box, never ASCII art in a code block.
- Docs ship in the same PR as the change they describe.

## Comments

- A comment says why the code is the way it is, or names the rule it follows. It doesn't narrate what the next line does.
- No commented-out code, and no notes about how the change was made.
