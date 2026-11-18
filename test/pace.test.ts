import assert from "node:assert/strict";
import { describe, it } from "node:test";
import { DEFAULT_PACE, HOUR, MINUTE, Pacer } from "../src/ingest/pace.ts";

/** 10:00 WITA on 17 Nov 2026. */
const MORNING = Date.parse("2026-11-17T02:00:00Z");

/** Runs a pacer the way the loop does: wait, then send, for `n` requests. */
function drive(p: Pacer, start: number, n: number) {
  let now = start;
  const times: number[] = [];
  for (let i = 0; i < n; i++) {
    // The loop asks again after every wait, since one limit can follow another.
    for (let w = p.wait(now); w > 0; w = p.wait(now)) now += w;
    times.push(now);
    p.sent(now);
  }
  return times;
}

describe("pace", () => {
  it("spaces requests by a random 40 to 100 s, never a fixed interval", () => {
    const p = new Pacer({ burstMin: 1000, burstMax: 1000 });
    const times = drive(p, MORNING, 20);
    const gaps = times.slice(1).map((t, i) => t - times[i]!);
    for (const g of gaps) assert.ok(g >= 40_000 && g < 100_000, `gap ${g}`);
    assert.ok(new Set(gaps).size > 10, "gaps vary");
  });

  it("takes a 10 to 20 min break after a run of 15 to 25 requests", () => {
    const p = new Pacer();
    const times = drive(p, MORNING, 60);
    const gaps = times.slice(1).map((t, i) => t - times[i]!);
    const breaks = gaps.map((g, i) => [g, i] as const).filter(([g]) => g >= 10 * MINUTE);
    assert.ok(breaks.length >= 2, "at least two breaks in 60 requests");
    for (const [g] of breaks) assert.ok(g >= 10 * MINUTE + 40_000 && g < 20 * MINUTE + 100_000, `break ${g}`);
    const first = breaks[0]![1] + 1;
    assert.ok(first >= 15 && first <= 25, `first break after ${first}`);
  });

  it("never makes more than 40 requests in any hour", () => {
    const p = new Pacer({ minGapMs: 1_000, maxGapMs: 2_000, burstMin: 1000, burstMax: 1000 });
    const times = drive(p, MORNING, 120);
    for (const t of times) assert.ok(times.filter((x) => x > t - HOUR && x <= t).length <= 40);
  });

  it("never makes more than 400 requests in a day", () => {
    const p = new Pacer({ minGapMs: 1_000, maxGapMs: 2_000, burstMin: 1e6, burstMax: 1e6, perHour: 1e6, quietFrom: 0, quietUntil: 0 });
    const times = drive(p, MORNING, 401);
    assert.ok(times[400]! - times[0]! >= 24 * HOUR);
  });

  it("stays quiet from 23:00 to 06:00 WITA, starting again within 30 min of 06:00", () => {
    const p = new Pacer();
    const late = Date.parse("2026-11-17T15:30:00Z"); // 23:30 WITA
    const wait = p.wait(late);
    const start = late + wait;
    const sixWita = Date.parse("2026-11-17T22:00:00Z"); // 06:00 WITA next day
    assert.ok(start >= sixWita && start < sixWita + DEFAULT_PACE.morningJitterMs, new Date(start).toISOString());
    // Asking again in the night gives the same morning, not a new random one.
    assert.equal(late + 3 * HOUR + p.wait(late + 3 * HOUR), start);
    assert.equal(new Pacer().wait(MORNING), 0);
  });
});
