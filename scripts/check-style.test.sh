#!/usr/bin/env bash
# Self-test for scripts/check-style.sh: builds throwaway repos and checks that
# each rule fires on a bad line and stays quiet on a good one.
#
# Usage: bash scripts/check-style.test.sh
set -euo pipefail

here="$(cd "$(dirname "$0")" && pwd)"
check="$here/check-style.sh"
em="$(printf '\xe2\x80\x94')"
en="$(printf '\xe2\x80\x93')"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

failed=0
n=0

# case <name> <want: pass|fail> <file> <content>
case_() {
  local name="$1" want="$2" file="$3" content="$4" dir got
  n=$((n + 1))
  dir="$tmp/$n"
  mkdir -p "$dir/$(dirname "$file")"
  git -C "$dir" init -q
  printf '%s\n' "$content" >"$dir/$file"
  if bash "$check" "$dir" >/dev/null 2>&1; then got=pass; else got=fail; fi
  if [ "$got" != "$want" ]; then
    echo "not ok: $name (wanted $want, got $got)"
    failed=1
  fi
}

case_ "plain prose passes" pass README.md "A plain sentence, with a comma."
case_ "em dash in prose" fail README.md "One thing $em another."
case_ "em dash in code" fail main.go "// one thing $em another"
case_ "em dash in a golden is ignored" pass internal/testdata/out.json "\"a $em b\""
case_ "en dash as a break" fail docs/a.md "One thing $en another."
case_ "en dash in a range passes" pass docs/a.md "It takes 25${en}36 ms."
case_ "double hyphen as a break" fail docs/a.md "One thing -- another."
case_ "double hyphen in a fenced command passes" pass docs/a.md $'```bash\ngit log -- path\n```'
case_ "double hyphen in inline code passes" pass docs/a.md 'Find it with `git log -- path` first.'
case_ "word to avoid in inline code passes" pass docs/a.md 'Set `robust` to true.'
case_ "double hyphen in code passes" pass main.go "// git log -- path"
case_ "word to avoid in prose" fail docs/a.md "A robust tool."
case_ "word to avoid in code passes" pass main.go "var robust = true"
case_ "the style doc may list the words" pass docs/style/writing.md "Avoid: robust, seamless."
case_ "heading with a period" fail docs/a.md "## A heading."
case_ "heading with an ellipsis passes" pass docs/a.md "## Loading..."
case_ "shell comment in a fence passes" pass docs/a.mdx $'```bash\n# Run it once.\n```'

if [ "$failed" -ne 0 ]; then
  echo "check-style self-test failed"
  exit 1
fi
echo "check-style self-test: ok ($n cases)"
