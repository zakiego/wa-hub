// @vitest-environment node
import { readFileSync } from "node:fs"
import { describe, expect, it } from "vitest"
import { CATEGORIES, PR_URL, bumpVersion, checkChangelog, compareVersions, cutRelease, parseChangelog, suggestBump } from "./changelog"

// Per repo: where the changelog and the root package.json sit from this file.
const CHANGELOG = readFileSync(new URL("../content/docs/changelog.mdx", import.meta.url), "utf8")
const ROOT_PKG = JSON.parse(readFileSync(new URL("../../../package.json", import.meta.url), "utf8")) as { version: string }

const [A, B] = CATEGORIES
const pr = (n: number) => `([#${n}](${PR_URL}${n}))`
const sample = (unreleased: string, releases = `## 0.2.0 (2026-11-11)\n\n### ${A}\n\n- Added: First. ${pr(1)}\n`) =>
  `---\ntitle: Changelog\n---\n\nIntro.\n\n## Unreleased\n\n${unreleased}\n\n${releases}\n## Planned\n\n- Later.\n`

describe("the real changelog", () => {
  it("matches the root package.json version and every rule", () => {
    expect(checkChangelog(CHANGELOG, ROOT_PKG.version)).toEqual([])
  })
})

describe("checkChangelog", () => {
  it("passes a well-formed file", () => {
    expect(checkChangelog(sample("Nothing yet."), "0.2.0")).toEqual([])
  })

  it("passes a changelog with no release only while the version is 0.0.0", () => {
    expect(checkChangelog(sample(`### ${A}\n\n- Added: First.`, ""), "0.0.0")).toEqual([])
    expect(checkChangelog(sample("Nothing yet.", ""), "0.1.0").join()).toMatch(/has no release/)
  })

  it("catches a version bumped without a release", () => {
    expect(checkChangelog(sample(`### ${A}\n\n- Added: New thing.`), "0.3.0").join()).toMatch(/package.json says 0.3.0/)
  })

  it("catches a sloppy heading", () => {
    expect(checkChangelog(sample("Nothing yet.", "## v0.2.0 - 2026-11-11\n\n- First.\n"), "0.2.0").join()).toMatch(/should look like/)
  })

  it("catches releases out of order, a fake date and an empty release", () => {
    const releases = `## 0.2.0 (2026-11-11)\n\n### ${A}\n\n- Added: One. ${pr(1)}\n\n## 0.3.0 (2026-02-30)\n\nNothing.\n`
    const problems = checkChangelog(sample("Nothing yet.", releases), "0.2.0").join("\n")
    expect(problems).toMatch(/0.3.0 is listed below 0.2.0/)
    expect(problems).toMatch(/not a real date/)
    expect(problems).toMatch(/has no bullet points/)
  })

  it("wants every released entry to end with its PR link", () => {
    const releases = `## 0.2.0 (2026-11-11)\n\n### Breaking\n\n- Linked. ${pr(4)}\n- Two PRs. ([#5](${PR_URL}5), [#6](${PR_URL}6))\n- Bare number. (#7)\n- Wrong link. ([#8](https://example.com/8))\n- No link.\n`
    const problems = checkChangelog(sample(`### ${A}\n\n- Fixed: Unreleased can wait for its PR.`, releases), "0.2.0")
    expect(problems).toHaveLength(3)
    expect(problems.join("\n")).toMatch(/0.2.0 entry doesn't end with its PR link/)
  })

  it("lets the first release go without PR links", () => {
    const releases = `## 0.1.0 (2026-11-11)\n\n### ${A}\n\n- Added: What existed before the changelog.\n`
    expect(checkChangelog(sample("Nothing yet.", releases), "0.1.0")).toEqual([])
  })

  it("wants category headings in order and a type on every entry", () => {
    const problems = checkChangelog(sample(`### ${B}\n\n- Added: One.\n\n### ${A}\n\n- Two.\n\n### Misc\n\n- Fixed: Three.`), "0.2.0").join("\n")
    expect(problems).toMatch(new RegExp(`"${A}" in Unreleased is out of order`))
    expect(problems).toMatch(/entry should start with "Added: "/)
    expect(problems).toMatch(/"### Misc" in Unreleased isn't one of/)
  })

  it("wants entries under a category, except Breaking's sub-steps", () => {
    expect(checkChangelog(sample("- Loose."), "0.2.0").join()).toMatch(/isn't under a category/)
    expect(checkChangelog(sample(`### Breaking\n\n- Do this.\n  - Step.\n\n### ${A}\n\n- Added: Thing.`), "0.2.0")).toEqual([])
  })

  it("wants entries short, not counting the type or the PR links", () => {
    const words = (n: number) => Array.from({ length: n }, () => "word").join(" ")
    const ok = `## 0.2.0 (2026-11-11)\n\n### ${A}\n\n- Fixed: ${words(30)} ([#1](${PR_URL}1), [#2](${PR_URL}2))\n`
    expect(checkChangelog(sample("Nothing yet.", ok), "0.2.0")).toEqual([])
    const long = checkChangelog(sample(`### ${A}\n\n- Fixed: ${words(31)}`), "0.2.0")
    expect(long.join()).toMatch(/Unreleased entry is 31 words, keep it to 30/)
  })

  it("ignores headings inside code fences", () => {
    expect(checkChangelog(sample("```md\n## 9.9.9\n```"), "0.2.0")).toEqual([])
  })
})

describe("cutRelease", () => {
  it("moves Unreleased under the new heading and empties it", () => {
    const next = cutRelease(sample(`### ${A}\n\n- Fixed: A fix. ${pr(2)}`), "0.2.1", "2026-11-12")
    const parsed = parseChangelog(next)
    expect(parsed.unreleased).toBe("Nothing yet.")
    expect(parsed.releases.map((r) => r.version)).toEqual(["0.2.1", "0.2.0"])
    expect(parsed.releases[0]!.body).toBe(`### ${A}\n\n- Fixed: A fix. ${pr(2)}`)
    expect(checkChangelog(next, "0.2.1")).toEqual([])
  })

  it("leaves an entry without a PR link for the check to catch", () => {
    const next = cutRelease(sample(`### ${A}\n\n- Fixed: A fix.`), "0.2.1", "2026-11-12")
    expect(checkChangelog(next, "0.2.1").join()).toMatch(/doesn't end with its PR link/)
  })

  it("refuses to cut a release with nothing in it", () => {
    expect(() => cutRelease(sample("Nothing yet."), "0.2.1", "2026-11-12")).toThrow(/nothing to release/)
  })
})

describe("versions", () => {
  it("bumps and compares", () => {
    expect(bumpVersion("0.1.9", "patch")).toBe("0.1.10")
    expect(bumpVersion("0.1.9", "minor")).toBe("0.2.0")
    expect(bumpVersion("0.9.3", "major")).toBe("1.0.0")
    expect(bumpVersion("0.0.0", "minor")).toBe("0.1.0")
    expect(compareVersions("0.10.0", "0.9.0")).toBeGreaterThan(0)
  })
})

describe("suggestBump", () => {
  it("has nothing to suggest when Unreleased is empty", () => {
    expect(suggestBump(sample("Nothing yet."), "0.2.0").bump).toBeNull()
  })
  it("makes the first release a minor, so it lands on 0.1.0", () => {
    expect(suggestBump(sample(`### ${A}\n\n- Fixed: A fix.`, ""), "0.0.0")).toEqual({ bump: "minor", reason: "the first release" })
  })
  it("picks patch for fixes only", () => {
    expect(suggestBump(sample(`### ${A}\n\n- Fixed: A fix.\n\n### ${B}\n\n- Fixed: Another.`), "0.2.0").bump).toBe("patch")
  })
  it("picks minor for anything added or changed", () => {
    expect(suggestBump(sample(`### ${A}\n\n- Added: A thing.\n- Fixed: A fix.`), "0.2.0")).toEqual({ bump: "minor", reason: "has Added" })
    expect(suggestBump(sample(`### ${A}\n\n- Changed: A change.`), "1.2.0").bump).toBe("minor")
  })
  it("keeps breaking changes on minor before 1.0 and major after", () => {
    expect(suggestBump(sample("### Breaking\n\n- Add FOO."), "0.4.0").bump).toBe("minor")
    expect(suggestBump(sample("### Breaking\n\n- Add FOO."), "1.4.0").bump).toBe("major")
  })
  it("treats an entry without a type as a minor", () => {
    expect(suggestBump(sample(`### ${A}\n\n- Fixed: A fix.\n- A thing.`), "0.2.0").bump).toBe("minor")
  })
})
