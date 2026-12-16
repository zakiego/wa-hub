#!/usr/bin/env bash
# Enforces the parts of docs/style/writing.md a script can check, on repo
# files (tracked and untracked, not ignored), commit messages, and the PR
# title and body when CI passes them in PR_TITLE and PR_BODY. Exits 1 and
# prints each hit when something breaks a rule.
#
#   1. No em dash anywhere.
#   2. No en dash or double hyphen used as a sentence break, in prose.
#   3. None of the words to avoid, in prose.
#   4. No Markdown heading that ends with a period.
#
# Prose is the Markdown, MDX, Astro and site TSX files, outside fenced code
# blocks. Rules 2 to 4 only run there, because code has `--flags`, shell
# comments that start with `#`, and identifiers that contain the words.
#
# Which commits are checked:
#   STYLE_COMMITS=<rev-list range>   that range (CI passes the pushed or PR range)
#   otherwise                        commits not on the upstream branch yet
# Checking only new commits keeps one bad commit that already landed from
# failing every later run, since history is never rewritten.
#
# Usage: bash scripts/check-style.sh [repo-root]
set -euo pipefail

root="${1:-$(git rev-parse --show-toplevel)}"
cd "$root"
if ! git rev-parse --git-dir >/dev/null 2>&1; then
  echo "style: not a git repository: $root" >&2
  exit 2
fi

# Built from bytes so this file passes its own check.
em="$(printf '\xe2\x80\x94')"
en="$(printf '\xe2\x80\x93')"

# Paths the rules don't apply to: lockfiles, images, frozen goldens. Add
# repo-specific paths at the end, each with its reason.
ignore=(
  ':!*pnpm-lock.yaml'
  ':!*go.sum'
  ':!*.svg'
  ':!**/testdata/**'
  # worst-case fixture data on purpose (a filename with an em dash)
  ':!apps/app/src/dev/fixtures.ts'
)

prose=('*.md' '*.mdx' '*.astro' 'apps/site/**/*.tsx')

# docs/style/writing.md, "Words to avoid". Whole words, any case.
banned='leverag(e|es|ed|ing)|utiliz(e|es|ed|ing)|seamless(ly)?|delv(e|es|ed|ing)|streamlin(e|es|ed|ing)|robust|comprehensive|crucial|pivotal|foster(s|ed|ing)?|elevat(e|es|ed|ing)'
# The file that lists the words may spell them.
banned_ok='^docs/style/writing\.md:'

fail=0
report() {
  echo "style: $1"
  fail=1
}

# Runs a search and stores its output in $hits. grep and git grep exit 0 on a
# match, 1 on no match, and 2 or more on an error, which must fail the check
# instead of reading as "no match".
search() {
  local rc=0
  hits="$("$@")" || rc=$?
  if [ "$rc" -gt 1 ]; then
    echo "style: search failed (exit $rc): $*" >&2
    exit 2
  fi
  [ "$rc" -eq 0 ]
}

# Every line of the prose files outside fenced code blocks, as file:line:text.
prose_lines() {
  local f
  while IFS= read -r -d '' f; do
    [ -f "$f" ] || continue
    awk -v name="$f" '/^[[:space:]]*(```|~~~)/ { fenced = !fenced; next } !fenced { print name ":" FNR ":" $0 }' "$f"
  done < <(git ls-files -z --cached --others --exclude-standard -- "${prose[@]}" "${ignore[@]}")
}

if search git grep --untracked -n -I -F "$em" -- . "${ignore[@]}"; then
  report "em dash (use a comma, a colon, a period or parentheses):"
  echo "$hits"
fi

text="$(prose_lines)"
# The same lines with inline code spans removed, so `git log -- path` and an
# identifier in backticks don't trip the dash and word rules.
plain="$(sed 's/`[^`]*`//g' <<<"$text")"

if search grep -E " $en | -- " <<<"$plain"; then
  report "en dash or double hyphen used as a sentence break:"
  echo "$hits"
fi

if search grep -i -w -E "$banned" <<<"$plain"; then
  hits="$(grep -v -E "$banned_ok" <<<"$hits" || true)"
  if [ -n "$hits" ]; then
    report "word to avoid (docs/style/writing.md):"
    echo "$hits"
  fi
fi

if search grep -E '^[^:]+\.mdx?:[0-9]+:#{1,6} .*[^.]\.$' <<<"$text"; then
  report "heading ends with a period:"
  echo "$hits"
fi

# Commit messages.
commits=()
if [ -n "${STYLE_COMMITS:-}" ]; then
  if ! git rev-list "$STYLE_COMMITS" >/dev/null 2>&1; then
    echo "check-style: can't resolve the commit range $STYLE_COMMITS" >&2
    exit 1
  fi
  while IFS= read -r sha; do commits+=("$sha"); done < <(git rev-list "$STYLE_COMMITS")
elif git rev-parse --verify -q '@{upstream}' >/dev/null 2>&1; then
  while IFS= read -r sha; do commits+=("$sha"); done < <(git rev-list '@{upstream}..HEAD')
fi
for sha in ${commits[@]+"${commits[@]}"}; do
  msg="$(git log -1 --format=%B "$sha")"
  if search grep -F "$em" <<<"$msg" || search grep -i -w -E "$banned" <<<"$msg"; then
    report "commit $sha breaks the writing rules: $(git log -1 --format=%s "$sha")"
  fi
done

for var in PR_TITLE PR_BODY; do
  value="${!var:-}"
  [ -z "$value" ] && continue
  if search grep -F "$em" <<<"$value" || search grep -i -w -E "$banned" <<<"$value"; then
    report "$var breaks the writing rules"
  fi
done

if [ "$fail" -ne 0 ]; then
  echo "style: see docs/style/writing.md"
  exit 1
fi
echo "style: ok (${#commits[@]} commits checked)"
