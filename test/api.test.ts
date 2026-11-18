import assert from "node:assert/strict";
import { describe, it } from "node:test";
import { createApp } from "../src/api/app.ts";
import { memoryTokens, mintToken } from "../src/api/tokens.ts";
import { accountOf } from "../src/shared/accounts.ts";
import { ftsQuery, MARK_END, MARK_START } from "../src/api/queries.ts";
import { businessMs, median, responseGaps, witaDay } from "../src/api/stats.ts";
import { Store } from "../src/ingest/store.ts";
import { createLocalStore, type ObjectStore } from "../src/shared/objects.ts";
import { freshDb, tempDir } from "./db.ts";
import { GROUP, at, dmLid, dmPn, edit, image, key, reaction, revoke, text, upsert } from "./fixtures.ts";

const NOW = Date.parse("2026-11-13T06:00:00Z"); // 14:00 WITA
const minted = mintToken({ name: "test", accounts: ["vorneo"], scopes: ["read", "triage"] });
const TOKEN = minted.token;
const tokens = memoryTokens([minted.record]);
/** The routes moved under /v1/accounts/<account>/ (ADR 0004); these tests are vorneo's. */
const v1 = (path: string) => path.replace(/^\/v1\/(?!accounts)/, "/v1/accounts/vorneo/");

async function setup(opts: { objects?: ObjectStore | null } = {}) {
  const db = await freshDb();
  const store = new Store(db);
  const logs: string[] = [];
  const objects = opts.objects === undefined ? createLocalStore(tempDir()) : opts.objects;
  const app = createApp({ accounts: [{ account: accountOf("vorneo"), db, objects }], tokens, now: () => NOW, log: (l) => logs.push(l) });
  const call = async (path: string, init: RequestInit & { actor?: string } = {}) => {
    const headers = new Headers(init.headers);
    if (!headers.has("authorization")) headers.set("authorization", `Bearer ${TOKEN}`);
    if (init.actor) headers.set("x-actor", init.actor);
    if (init.body) headers.set("content-type", "application/json");
    const res = await app.request(v1(path), { ...init, headers });
    return { status: res.status, body: (await res.json()) as Record<string, any> };
  };
  return { db, store, call, logs, app, objects };
}

describe("auth", () => {
  it("refuses a missing or wrong bearer, and a write without an actor", async () => {
    const { call } = await setup();
    assert.equal((await call("/v1/chats", { headers: { authorization: "" } })).status, 401);
    assert.equal((await call("/v1/chats", { headers: { authorization: "Bearer nope" } })).status, 401);
    assert.equal((await call("/v1/chats")).status, 200);
    assert.equal((await call("/v1/chats/1/notes", { method: "POST", body: JSON.stringify({ body: "x" }) })).status, 400);
  });

  it("fails closed when no token is configured", async () => {
    const db = await freshDb();
    const app = createApp({ accounts: [{ account: accountOf("vorneo"), db, objects: null }], tokens: memoryTokens([]), log: () => {} });
    assert.equal((await app.request("/v1/accounts/vorneo/chats", { headers: { authorization: "Bearer " } })).status, 503);
    assert.equal((await app.request("/livez")).status, 200);
  });
});

describe("inbox", () => {
  it("lists waiting DMs oldest first, never groups, and counts the tabs", async () => {
    const { store, call } = await setup();
    await store.ingest("messages.upsert", upsert([text(dmPn(), "Pertama", at("2026-11-13T01:00:00Z"), "Bu Rahmah")]), NOW);
    await store.ingest("messages.upsert", upsert([text(key({ remoteJid: "6280000000555@s.whatsapp.net" }), "Kedua", at("2026-11-13T00:00:00Z"))]), NOW);
    await store.ingest("messages.upsert", upsert([text(key({ remoteJid: GROUP, participant: "6280000000556@s.whatsapp.net" }), "Grup", at("2026-11-13T02:00:00Z"))]), NOW);
    const { body } = await call("/v1/chats");
    assert.deepEqual(body.chats.map((c: any) => c.lastPreview.body), ["Kedua", "Pertama"]);
    assert.deepEqual(body.counts, { unanswered: 2, snoozed: 0, all: 3 });
    assert.equal(body.chats[1].profileName, "Bu Rahmah");
    const all = await call("/v1/chats?tab=all");
    assert.equal(all.body.chats[0].kind, "group");
  });

  it("pages the all tab with a cursor", async () => {
    const { store, call } = await setup();
    for (let i = 0; i < 5; i++) {
      await store.ingest("messages.upsert", upsert([text(key({ remoteJid: `628000000070${i}@s.whatsapp.net` }), `m${i}`, at("2026-11-13T01:00:00Z") + i)]), NOW);
    }
    const p1 = await call("/v1/chats?tab=all&limit=2");
    assert.deepEqual(p1.body.chats.map((c: any) => c.lastPreview.body), ["m4", "m3"]);
    const p2 = await call(`/v1/chats?tab=all&limit=2&cursor=${p1.body.nextCursor}`);
    assert.deepEqual(p2.body.chats.map((c: any) => c.lastPreview.body), ["m2", "m1"]);
  });

  it("done hides a chat, snooze hides it until it runs out, both are audited", async () => {
    const { db, store, call } = await setup();
    await store.ingest("messages.upsert", upsert([text(dmPn(), "Halo", at("2026-11-13T01:00:00Z"))]), NOW);
    const id = (await db.get<{ id: number }>("SELECT id FROM chats"))!.id;

    const done = await call(`/v1/chats/${id}/state`, { method: "POST", actor: "owner@vorneo.id", body: JSON.stringify({ state: "done" }) });
    assert.equal(done.body.chat.state, "done");
    assert.equal(done.body.chat.needsReply, true, "done never touches the derived columns");
    assert.equal((await call("/v1/chats")).body.chats.length, 0);

    const bad = await call(`/v1/chats/${id}/state`, { method: "POST", actor: "owner@vorneo.id", body: JSON.stringify({ state: "snoozed", until: NOW - 1 }) });
    assert.equal(bad.status, 400);
    await call(`/v1/chats/${id}/state`, { method: "POST", actor: "owner@vorneo.id", body: JSON.stringify({ state: "snoozed", until: NOW + 3600_000 }) });
    assert.equal((await call("/v1/chats")).body.counts.snoozed, 1);

    const events = (await call(`/v1/chats/${id}`)).body.events;
    assert.deepEqual(events.map((e: any) => [e.kind, e.actor]), [["state", "owner@vorneo.id"], ["state", "owner@vorneo.id"]]);
    assert.deepEqual(JSON.parse(events[1].body), { from: "done", to: "snoozed", until: NOW + 3600_000 });
  });

  it("notes are kept with their author", async () => {
    const { db, store, call } = await setup();
    await store.ingest("messages.upsert", upsert([text(dmPn(), "Halo", at("2026-11-13T01:00:00Z"))]), NOW);
    const id = (await db.get<{ id: number }>("SELECT id FROM chats"))!.id;
    const r = await call(`/v1/chats/${id}/notes`, { method: "POST", actor: "owner@vorneo.id", body: JSON.stringify({ body: "  Survei Sabtu jam 9  " }) });
    assert.equal(r.body.events[0].body, "Survei Sabtu jam 9");
    assert.equal((await call(`/v1/chats/${id}/notes`, { method: "POST", actor: "x", body: JSON.stringify({ body: " " }) })).status, 400);
  });

  it("a thread carries edits, revokes, reactions, quotes and media, oldest first", async () => {
    const { db, store, call } = await setup();
    const t = at("2026-11-13T01:00:00Z");
    const ask = dmPn();
    const reply = dmPn(true);
    const photo = dmPn();
    await store.ingest("messages.upsert", upsert([text(ask, "Harga?", t)]), NOW);
    await store.ingest(
      "messages.upsert",
      upsert([{ key: reply, messageTimestamp: t + 60, message: { extendedTextMessage: { text: "405 jt", contextInfo: { stanzaId: ask.id } } } }]),
      NOW,
    );
    await store.ingest("messages.upsert", upsert([edit(dmPn(true), reply.id, "450 jt", t + 70)]), NOW);
    await store.ingest("messages.upsert", upsert([reaction(dmPn(), reply.id, "👍", t + 80)]), NOW);
    await store.ingest("messages.upsert", upsert([image(photo, "Depan", t + 90)]), NOW);
    await store.ingest("messages.upsert", upsert([revoke(dmPn(), photo.id, t + 100)]), NOW);
    const id = (await db.get<{ id: number }>("SELECT id FROM chats"))!.id;

    const { body } = await call(`/v1/chats/${id}`);
    assert.equal(body.messages.length, 3, "the reaction rides on its target");
    const [m1, m2, m3] = body.messages;
    assert.equal(m1.body, "Harga?");
    assert.equal(m2.body, "450 jt");
    assert.equal(m2.originalBody, "405 jt");
    assert.equal(m2.quoted.body, "Harga?");
    assert.deepEqual(m2.reactions, [{ emoji: "👍", fromMe: false, senderName: null }]);
    assert.equal(m3.media.kind, "image");
    assert.equal(m3.media.status, "pending");
    assert.equal(m3.revokedAt, (t + 100) * 1000);
    assert.equal(m3.body, "Depan");
  });

  it("pages a long thread backwards", async () => {
    const { db, store, call } = await setup();
    const t = at("2026-11-01T01:00:00Z");
    await store.ingest("messages.upsert", upsert(Array.from({ length: 250 }, (_, i) => text(dmPn(), `#${i}`, t + i))), NOW);
    const id = (await db.get<{ id: number }>("SELECT id FROM chats"))!.id;
    const p1 = await call(`/v1/chats/${id}`);
    assert.equal(p1.body.messages.length, 100);
    assert.equal(p1.body.messages.at(-1).body, "#249");
    assert.equal(p1.body.hasOlder, true);
    const p3 = await call(`/v1/chats/${id}?before=${p1.body.messages[0].id}&limit=200`);
    assert.equal(p3.body.messages.length, 150);
    assert.equal(p3.body.messages[0].body, "#0");
    assert.equal(p3.body.hasOlder, false);
    assert.equal(p3.body.hasNewer, true);
    assert.equal(p1.body.hasNewer, false);

    // A search hit deep in the thread lands mid-page, with room on both sides.
    const hit = p3.body.messages.find((m: any) => m.body === "#40");
    const around = await call(`/v1/chats/${id}?around=${hit.id}`);
    const bodies = around.body.messages.map((m: any) => m.body);
    assert.ok(bodies.includes("#40"));
    assert.equal(bodies[0], "#0");
    assert.equal(bodies.at(-1), "#90");
    assert.equal(around.body.hasNewer, true);
  });

  it("search finds words, prefixes and numbers, and quotes what people type", async () => {
    const { store, call } = await setup();
    await store.ingest("messages.upsert", upsert([text(dmPn(), "Rumah dijual di Banjarbaru, SHM", at("2026-11-13T01:00:00Z"), "Bu Rahmah")]), NOW);
    await store.ingest("messages.upsert", upsert([text(dmLid(), 'Tanah "kavling" OR NOT dekat', at("2026-11-13T01:05:00Z"))]), NOW);
    const r = await call(`/v1/search?q=${encodeURIComponent("rumah banjar")}`);
    assert.equal(r.body.messages.length, 1);
    assert.ok(r.body.messages[0].snippet.includes(`${MARK_START}Rumah${MARK_END}`));
    const tricky = await call(`/v1/search?q=${encodeURIComponent('"kavling" OR NOT')}`);
    assert.equal(tricky.body.messages.length, 1);
    const byNumber = await call("/v1/search?q=0800-0000-0101");
    assert.equal(byNumber.body.chats.length, 1);
    const byName = await call("/v1/search?q=rahmah");
    assert.equal(byName.body.chats.length, 1);
    assert.equal(ftsQuery("  "), null);
  });
});

describe("health, status and stats", () => {
  it("health is ok only with an open socket and a fresh pulse", async () => {
    const { store, call } = await setup();
    let h = await call("/health/vorneo", { headers: { authorization: "" } });
    assert.equal(h.body.ok, false);
    await store.setSocket("open", null, NOW - 60_000);
    h = await call("/health/vorneo");
    assert.equal(h.body.ok, true);
    await store.setSocket("open", null, NOW - 20 * 60_000);
    assert.equal((await call("/health/vorneo")).body.stale, true);
    await store.heartbeat(NOW - 2 * 60_000);
    assert.equal((await call("/health/vorneo")).body.ok, true);
    await store.setSocket("parked", "logged out", NOW);
    const parked = await call("/health/vorneo");
    assert.equal(parked.body.ok, false);
    assert.equal(parked.body.detail, undefined, "no park reason without a token");
    assert.equal((await call("/v1/status")).body.health.detail, "logged out");
    const all = await call("/health");
    assert.deepEqual([all.body.ok, all.body.accounts.vorneo.socket], [false, "parked"]);
  });

  it("status counts media and history", async () => {
    const { store, call } = await setup();
    await store.ingest("messages.upsert", upsert([image(dmPn(), null, at("2026-11-13T01:00:00Z"))]), NOW);
    const s = await call("/v1/status");
    assert.equal(s.body.media.pending, 1);
    assert.equal(s.body.totals.messages, 1);
    assert.equal(s.body.account.historySync, "pending");
    assert.equal(s.body.totals.avatarsPending, 1);
    assert.equal(s.body.totals.avatarsStored, 0);
  });

  it("a chat item carries its profile photo's key once one is stored", async () => {
    const { db, store, call } = await setup();
    await store.ingest("messages.upsert", upsert([text(dmPn(), "halo", at("2026-11-13T01:00:00Z"))]), NOW);
    const before = await call("/v1/chats?tab=all");
    assert.equal(before.body.chats[0].avatarKey, null);
    const key = `avatars/vorneo/${"d".repeat(64)}`;
    await db.run("UPDATE chats SET avatar_key = ?, avatar_at = ?", [key, NOW]);
    const after = await call("/v1/chats?tab=all");
    assert.equal(after.body.chats[0].avatarKey, key);
    assert.equal((await call(`/v1/chats/${after.body.chats[0].id}`)).body.chat.avatarKey, key);
    const s = await call("/v1/status");
    assert.equal(s.body.totals.avatarsStored, 1);
    assert.equal(s.body.totals.avatarsPending, 0);
  });

  it("business hours count 08:00 to 21:00 WITA only", async () => {
    const wita = (iso: string) => Date.parse(`${iso}+08:00`);
    assert.equal(businessMs(wita("2026-11-13T09:00:00"), wita("2026-11-13T09:30:00")), 30 * 60_000);
    // 20:30 to 08:30 next day: 30 min that evening, 30 min next morning.
    assert.equal(businessMs(wita("2026-11-13T20:30:00"), wita("2026-11-14T08:30:00")), 60 * 60_000);
    assert.equal(businessMs(wita("2026-11-13T22:00:00"), wita("2026-11-14T07:00:00")), 0);
    assert.equal(witaDay(wita("2026-11-13T23:30:00")), "2026-11-13");
    assert.equal(median([5, 1, 3]), 3);
    assert.equal(median([4, 1, 3, 2]), 3);
  });

  it("response gaps start at the first message of a burst", async () => {
    const m = (direction: string, sent_at: number, type = "text") => ({ chat_id: 1, direction, type, revoked_at: null, sent_at });
    assert.deepEqual(responseGaps([m("in", 10), m("in", 20), m("in", 25, "reaction"), m("out", 50), m("out", 60), m("in", 70)]), [{ start: 10, end: 50 }]);
  });

  it("stats per WITA day", async () => {
    const { store, call } = await setup();
    // 09:00 WITA question, 09:20 WITA answer.
    await store.ingest("messages.upsert", upsert([text(dmPn(), "Tanya", at("2026-11-13T01:00:00Z"))]), NOW);
    await store.ingest("messages.upsert", upsert([text(dmPn(true), "Jawab", at("2026-11-13T01:20:00Z"))]), NOW);
    await store.ingest("messages.upsert", upsert([text(key({ remoteJid: "6280000000777@s.whatsapp.net" }), "Belum dijawab", at("2026-11-13T02:00:00Z"))]), NOW);
    // Both chats began live, so their first message is their first day.
    const s = await call("/v1/stats?days=7");
    assert.equal(s.body.series.length, 7);
    const today = s.body.series.at(-1);
    assert.deepEqual([today.day, today.in, today.out, today.newChats], ["2026-11-13", 2, 1, 2]);
    assert.equal(s.body.historyPending, 0);
    assert.equal(s.body.totals.medianResponseMs, 20 * 60_000);
    assert.equal(s.body.totals.waitingOver2h, 1);
  });

  it("leaves a chat known only from history out of new chats until its backfill is done", async () => {
    const { store, call } = await setup();
    await store.ingest("messages.upsert", upsert([text(dmPn(), "Lama", at("2026-11-12T01:00:00Z"))], "append"), NOW);
    let s = await call("/v1/stats?days=7");
    assert.equal(s.body.totals.newChats, 0);
    assert.equal(s.body.historyPending, 1);

    await store.db.run("UPDATE chats SET backfill = 'done'");
    s = await call("/v1/stats?days=7");
    assert.equal(s.body.totals.newChats, 1);
    assert.equal(s.body.historyPending, 0);
  });

  it("keeps an old chat that writes again live as unknown, not new", async () => {
    const { store, call } = await setup();
    await store.ingest("messages.upsert", upsert([text(dmPn(), "Lama", at("2026-11-12T01:00:00Z"))], "append"), NOW);
    await store.ingest("messages.upsert", upsert([text(dmPn(), "Masih ada?", at("2026-11-13T01:00:00Z"))]), NOW);
    const s = await call("/v1/stats?days=7");
    assert.equal(s.body.totals.newChats, 0);
    assert.equal(s.body.historyPending, 1);
  });
});

describe("media", () => {
  const KEY = `media/vorneo/2026/11/${"c".repeat(64)}`;
  const get = (app: Awaited<ReturnType<typeof setup>>["app"], path: string, headers: Record<string, string> = {}) =>
    app.request(v1(path), { headers: { authorization: `Bearer ${TOKEN}`, ...headers } });

  it("needs the bearer like every /v1 route", async () => {
    const { app } = await setup();
    assert.equal((await app.request(v1(`/v1/media/${KEY}`))).status, 401);
    assert.equal((await app.request(v1(`/v1/media/${KEY}`), { headers: { authorization: "Bearer nope" } })).status, 401);
  });

  it("answers 404 for any key the ingest process wouldn't write", async () => {
    const { app, objects } = await setup();
    await objects!.put("health/heartbeat.json", "{}", "application/json");
    for (const bad of [
      "health/heartbeat.json",
      `media/vorneo/2026/11/${"C".repeat(64)}`,
      `media/vorneo/2026/1/${"c".repeat(64)}`,
      `media/vorneo/2026/11/${"c".repeat(63)}`,
      `media/../media/vorneo/2026/11/${"c".repeat(64)}`,
      `media/vorneo/2026/11/${"c".repeat(64)}/x`,
      "media%2F..%2F..%2Fetc%2Fpasswd",
      "%E0%A4%A",
      `avatars/vorneo/${"d".repeat(63)}`,
      `avatars/vorneo/2026/11/${"d".repeat(64)}`,
      `avatars/../media/vorneo/${"d".repeat(64)}`,
      `avatar/vorneo/${"d".repeat(64)}`,
    ]) {
      assert.equal((await get(app, `/v1/media/${bad}`)).status, 404, bad);
    }
    assert.equal((await get(app, `/v1/media/${KEY}`)).status, 404, "a valid key with no object");
  });

  it("streams the object with only its four headers, and passes Range and If-None-Match", async () => {
    const { app, objects } = await setup();
    await objects!.put(KEY, new Uint8Array([1, 2, 3, 4, 5, 6, 7, 8, 9, 10]), "audio/ogg");
    const full = await get(app, `/v1/media/${KEY}`);
    assert.equal(full.status, 200);
    assert.equal(full.headers.get("content-type"), "audio/ogg");
    assert.equal(full.headers.get("content-length"), "10");
    assert.deepEqual([...full.headers.keys()].sort(), ["cache-control", "content-length", "content-type", "etag"]);
    assert.equal(full.headers.get("cache-control"), "private, max-age=86400");
    assert.deepEqual([...new Uint8Array(await full.arrayBuffer())], [1, 2, 3, 4, 5, 6, 7, 8, 9, 10]);

    const part = await get(app, `/v1/media/${KEY}`, { range: "bytes=2-4" });
    assert.equal(part.status, 206);
    assert.equal(part.headers.get("content-range"), "bytes 2-4/10");
    assert.deepEqual([...new Uint8Array(await part.arrayBuffer())], [3, 4, 5]);

    const cached = await get(app, `/v1/media/${KEY}`, { "if-none-match": full.headers.get("etag")! });
    assert.equal(cached.status, 304);
    assert.equal(await cached.text(), "");
  });

  it("serves a profile photo under its avatars/ key", async () => {
    const { app, objects } = await setup();
    const avatar = `avatars/vorneo/${"d".repeat(64)}`;
    await objects!.put(avatar, new Uint8Array([0xff, 0xd8, 0xff]), "image/jpeg");
    const res = await get(app, `/v1/media/${avatar}`);
    assert.equal(res.status, 200);
    assert.equal(res.headers.get("content-type"), "image/jpeg");
  });

  it("says so when no object store is configured", async () => {
    const { app } = await setup({ objects: null });
    assert.equal((await get(app, `/v1/media/${KEY}`)).status, 503);
  });

  it("hides the store's own error behind a 502", async () => {
    const failing: ObjectStore = {
      label: "failing",
      put: async () => {},
      get: async () => new Response('{"code":"unauthorized"}', { status: 401 }),
    };
    const { app, logs } = await setup({ objects: failing });
    const res = await get(app, `/v1/media/${KEY}`);
    assert.equal(res.status, 502);
    assert.ok(logs.some((l) => l.includes("store answered 401")));
  });
});
