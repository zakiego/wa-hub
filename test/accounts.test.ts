import assert from "node:assert/strict";
import { writeFileSync } from "node:fs";
import { join } from "node:path";
import { describe, it } from "node:test";
import { DEFAULT_POLICY, accountOf, loadRegistry, parseRegistry } from "../src/shared/accounts.ts";
import { offsetMs } from "../src/shared/tz.ts";
import { tempDir } from "./db.ts";

describe("account registry", () => {
  it("fills in defaults that copy vorneo's wa-inbox", () => {
    const r = parseRegistry({
      accounts: [
        { id: "vorneo", label: "Vorneo", database: "vorneo-wa", bucket: "vorneo-wa" },
        { id: "personal", label: "Personal", policy: { media: "on-demand" } },
      ],
    });
    const v = r.require("vorneo");
    assert.equal(v.database, "vorneo-wa");
    assert.equal(v.bucket, "vorneo-wa");
    assert.deepEqual(v.policy, DEFAULT_POLICY);
    const p = r.require("personal");
    assert.equal(p.database, "wa-personal");
    assert.equal(p.bucket, "wa-personal");
    assert.equal(p.policy.media, "on-demand");
    assert.equal(p.policy.groups, true);
    assert.deepEqual(r.ids(), ["vorneo", "personal"]);
  });

  it("refuses an unknown account instead of assuming one", () => {
    const r = parseRegistry({ accounts: [{ id: "vorneo" }] });
    assert.throws(() => r.require(undefined), /unknown account null/);
    assert.throws(() => r.require("personal"), /unknown account "personal"; known: vorneo/);
  });

  it("never lets two accounts share a database or a bucket", () => {
    assert.throws(() => parseRegistry({ accounts: [{ id: "a", database: "x" }, { id: "b", database: "x" }] }), /database x is used twice/);
    assert.throws(() => parseRegistry({ accounts: [{ id: "a", bucket: "x" }, { id: "b", bucket: "x" }] }), /bucket x is used twice/);
    assert.throws(() => parseRegistry({ accounts: [{ id: "a" }, { id: "a" }] }), /duplicate id a/);
    assert.throws(() => parseRegistry({ accounts: [] }), /at least one/);
  });

  it("checks ids, zones, hours and policy values", () => {
    assert.throws(() => accountOf("Vorneo"), /lowercase/);
    assert.throws(() => accountOf("a/b"), /lowercase/);
    assert.throws(() => accountOf("x", { policy: { timezone: "Mars/Olympus" } }), /unknown timezone/);
    assert.throws(() => accountOf("x", { policy: { businessHours: { open: 21, close: 8 } } }), /after open/);
    assert.throws(() => accountOf("x", { policy: { quietHours: { from: 24, until: 6 } } }), /0 to 23/);
    assert.throws(() => accountOf("x", { policy: { media: "some" as never } }), /all, on-demand or none/);
    assert.throws(() => accountOf("x", { policy: { groups: "yes" as never } }), /true or false/);
    assert.equal(accountOf("x", { policy: { transcription: "id" } }).policy.transcription, "id");
  });

  it("loads from WA_HUB_ACCOUNTS and fails loudly when the file is missing", () => {
    const dir = tempDir();
    const file = join(dir, "accts.json");
    writeFileSync(file, JSON.stringify({ accounts: [{ id: "vorneo" }] }));
    assert.deepEqual(loadRegistry({ WA_HUB_ACCOUNTS: file }).ids(), ["vorneo"]);
    assert.throws(() => loadRegistry({}, dir), /accounts\.json not found/);
  });

  it("ships an accounts.json that parses", () => {
    const r = loadRegistry({}, join(import.meta.dirname, ".."));
    assert.equal(r.require("vorneo").database, "vorneo-wa");
    assert.equal(r.require("personal").policy.media, "on-demand");
  });
});

describe("time zones", () => {
  it("gives WITA as +8 h and follows daylight saving where a zone has it", () => {
    const t = Date.parse("2026-11-17T02:00:00Z");
    assert.equal(offsetMs("Asia/Makassar", t), 8 * 3_600_000);
    assert.equal(offsetMs("Asia/Jakarta", t), 7 * 3_600_000);
    assert.equal(offsetMs("UTC", t), 0);
    assert.equal(offsetMs("Europe/Amsterdam", Date.parse("2026-07-01T12:00:00Z")), 2 * 3_600_000);
    assert.equal(offsetMs("Europe/Amsterdam", Date.parse("2026-01-01T12:00:00Z")), 3_600_000);
  });
});
