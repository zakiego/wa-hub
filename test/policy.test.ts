/** ADR 0005: the pace's quiet hours and the stats follow each account's zone and hours. */
import assert from "node:assert/strict";
import { describe, it } from "node:test";
import { HOUR, Pacer } from "../src/ingest/pace.ts";
import { stats } from "../src/api/stats.ts";
import { Store } from "../src/ingest/store.ts";
import { DEFAULT_POLICY } from "../src/shared/accounts.ts";
import { at, dmPn, text, upsert } from "./fixtures.ts";
import { freshDb } from "./db.ts";

describe("pace in the account's zone", () => {
  it("is quiet at 23:30 in Jakarta (WIB) while WITA is already past midnight", () => {
    const t = Date.parse("2026-11-17T16:30:00Z"); // 23:30 WIB, 00:30 WITA
    const wib = new Pacer({ timezone: "Asia/Jakarta", morningJitterMs: 0 });
    assert.equal(t + wib.wait(t), Date.parse("2026-11-17T23:00:00Z"), "06:00 WIB");
    const wita = new Pacer({ morningJitterMs: 0 });
    assert.equal(t + wita.wait(t), Date.parse("2026-11-17T22:00:00Z"), "06:00 WITA");
  });

  it("takes its own quiet hours, including a window that doesn't cross midnight", () => {
    const p = new Pacer({ timezone: "UTC", quietFrom: 1, quietUntil: 5, morningJitterMs: 0 });
    assert.equal(p.wait(Date.parse("2026-11-17T00:59:00Z")), 0);
    assert.equal(p.wait(Date.parse("2026-11-17T03:00:00Z")), 2 * HOUR);
    assert.equal(new Pacer({ timezone: "UTC", quietFrom: 1, quietUntil: 5 }).wait(Date.parse("2026-11-17T05:00:00Z")), 0);
  });
});

describe("stats in the account's zone and hours", () => {
  it("counts response time only inside the account's business hours, and days in its zone", async () => {
    const db = await freshDb("personal");
    const store = new Store(db);
    const NOW = Date.parse("2026-11-13T12:00:00Z");
    // 23:30 UTC on the 12th: still the 12th in UTC, already the 13th in WITA.
    await store.ingest("messages.upsert", upsert([text(dmPn(), "Malam", at("2026-11-12T23:30:00Z"))]), NOW);
    await store.ingest("messages.upsert", upsert([text(dmPn(true), "Pagi", at("2026-11-13T09:30:00Z"))]), NOW);

    const wita = await stats(db, "personal", { days: 2, now: NOW });
    assert.deepEqual(wita.series.map((d) => [d.day, d.in]), [["2026-11-12", 0], ["2026-11-13", 1]]);
    // 07:30 to 17:30 WITA, counted from 08:00: 9.5 h.
    assert.equal(wita.totals.medianResponseMs, 9.5 * HOUR);
    assert.equal(wita.businessHours.tz, DEFAULT_POLICY.timezone);

    const utc = await stats(db, "personal", { days: 2, now: NOW, policy: { timezone: "UTC", businessHours: { open: 9, close: 17 } } });
    assert.deepEqual(utc.series.map((d) => [d.day, d.in]), [["2026-11-12", 1], ["2026-11-13", 0]]);
    // 23:30 to 09:30 UTC, open from 09:00: 0.5 h.
    assert.equal(utc.totals.medianResponseMs, 0.5 * HOUR);
    assert.deepEqual(utc.businessHours, { open: 9, close: 17, tz: "UTC" });
  });
});
