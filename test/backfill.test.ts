import assert from "node:assert/strict";
import { describe, it } from "node:test";
import { Backfill, ON_DEMAND, type HistoryRequest } from "../src/ingest/backfill.ts";
import { Store } from "../src/ingest/store.ts";
import { freshDb } from "./db.ts";
import { at, CUSTOMER_LID, CUSTOMER_PN, dmLid, dmPn, historySet, key, OTHER_PN, text, upsert } from "./fixtures.ts";

type Call = { count: number; key: { remoteJid: string; fromMe: boolean; id: string }; ts: number };

/** A phone that answers each request with `pages.shift()`, stored through the store. */
async function harness(pages: Array<unknown[] | "silent">, opts: { online?: boolean } = {}) {
  const db = await freshDb();
  const store = new Store(db);
  const calls: Call[] = [];
  let clock = Date.parse("2026-11-17T02:00:00Z");
  let bf!: Backfill;
  const request: HistoryRequest = async (count, key, ts) => {
    calls.push({ count, key, ts });
    const page = pages.shift();
    if (page === undefined || page === "silent") return;
    // The answer lands asynchronously, like Baileys' event.
    setImmediate(async () => {
      await store.ingest("messaging-history.set", historySet(page, { syncType: ON_DEMAND }));
      bf.answered();
    });
  };
  bf = new Backfill({
    store,
    request: () => (opts.online === false ? null : request),
    log: () => {},
    now: () => clock,
    answerMs: 50,
  });
  return { db, store, bf, calls, tick: (ms: number) => (clock += ms) };
}

const chatRow = (db: Awaited<ReturnType<typeof freshDb>>) =>
  db.get<{ backfill: string; backfill_pages: number; backfill_misses: number; backfill_at: number }>(
    "SELECT backfill, backfill_pages, backfill_misses, backfill_at FROM chats",
  );

describe("history backfill", () => {
  it("pages back from the oldest stored message until the phone has nothing older", async () => {
    const older = [text(dmPn(false), "halo, masih ada?", at("2026-10-01T02:00:00Z")), text(dmPn(true), "masih", at("2026-10-01T02:05:00Z"))];
    const h = await harness([older, []]);
    await h.store.ingest("messages.upsert", upsert([text(dmPn(false), "jadi survei besok", at("2026-11-16T02:00:00Z"))]));

    assert.equal(await h.bf.step(), "older");
    assert.equal(h.calls[0]!.count, 50);
    assert.equal(h.calls[0]!.key.remoteJid, `${CUSTOMER_PN}@s.whatsapp.net`);
    assert.equal(h.calls[0]!.ts, at("2026-11-16T02:00:00Z") * 1000);
    assert.equal(Number((await h.db.get<{ n: number }>("SELECT count(*) AS n FROM messages"))!.n), 3);

    // The next request anchors on the oldest message the first page brought.
    assert.equal(await h.bf.step(), "done");
    assert.equal(h.calls[1]!.ts, at("2026-10-01T02:00:00Z") * 1000);
    assert.equal(h.calls[1]!.key.fromMe, false);
    const row = (await chatRow(h.db))!;
    assert.equal(row.backfill, "done");
    assert.equal(Number(row.backfill_pages), 1);

    assert.equal(await h.bf.step(), "idle");
    assert.equal(h.calls.length, 2);
  });

  it("asks under the LID when the chat has one", async () => {
    const h = await harness([[]]);
    await h.store.ingest("messages.upsert", upsert([text(dmLid(false, true), "pagi", at("2026-11-16T01:00:00Z"))]));
    await h.bf.step();
    assert.equal(h.calls[0]!.key.remoteJid, `${CUSTOMER_LID}@lid`);
  });

  it("retries a chat the phone didn't answer later, and gives up after three misses", async () => {
    const h = await harness(["silent", "silent", "silent"]);
    await h.store.ingest("messages.upsert", upsert([text(dmPn(false), "halo", at("2026-11-16T02:00:00Z"))]));

    assert.equal(await h.bf.step(), "missed");
    // Waiting out its retry: nothing is due.
    assert.equal(await h.bf.step(), "idle");
    h.tick(31 * 60_000);
    assert.equal(await h.bf.step(), "missed");
    h.tick(31 * 60_000);
    assert.equal(await h.bf.step(), "missed");
    const row = (await chatRow(h.db))!;
    assert.equal(row.backfill, "done");
    assert.equal(Number(row.backfill_misses), 3);
    h.tick(31 * 60_000);
    assert.equal(await h.bf.step(), "idle");
  });

  it("does nothing while the socket is down", async () => {
    const h = await harness([[]], { online: false });
    await h.store.ingest("messages.upsert", upsert([text(dmPn(false), "halo", at("2026-11-16T02:00:00Z"))]));
    assert.equal(await h.bf.step(), "offline");
    assert.equal(h.calls.length, 0);
  });

  it("starts with the chat that has the newest message", async () => {
    const h = await harness([[], []]);
    await h.store.ingest(
      "messages.upsert",
      upsert([
        text(key({ remoteJid: `${OTHER_PN}@s.whatsapp.net` }), "lama", at("2026-11-01T02:00:00Z")),
        text(dmPn(false), "baru", at("2026-11-16T02:00:00Z")),
      ]),
    );
    await h.bf.step();
    assert.equal(h.calls[0]!.key.remoteJid, `${CUSTOMER_PN}@s.whatsapp.net`);
  });
});
