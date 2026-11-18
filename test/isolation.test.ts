/**
 * ADR 0002: each account lives in its own database and bucket. Two accounts in one
 * process never see each other's rows or objects, through any query the API uses.
 */
import assert from "node:assert/strict";
import { describe, it } from "node:test";
import { counts, getChat, listChats, search, status } from "../src/api/queries.ts";
import { stats } from "../src/api/stats.ts";
import { Store } from "../src/ingest/store.ts";
import { accountOf } from "../src/shared/accounts.ts";
import { dbConfigFor, lumbungToken, openDb, tokenEnvName } from "../src/shared/db.ts";
import { requestMedia } from "../src/shared/media.ts";
import { mediaKey, objectStoreFor } from "../src/shared/objects.ts";
import { GROUP, at, dmPn, image, key, text, upsert } from "./fixtures.ts";
import { freshDb, tempDir } from "./db.ts";

const NOW = Date.parse("2026-11-13T06:00:00Z");
const vorneo = accountOf("vorneo", { database: "vorneo-wa", bucket: "vorneo-wa" });
const personal = accountOf("personal", { policy: { media: "on-demand" } });

async function twoAccounts() {
  const env = { DATA_DIR: tempDir() };
  const v = await openDb(dbConfigFor(env, vorneo), vorneo);
  const p = await openDb(dbConfigFor(env, personal), personal);
  return { env, v, p, vs: new Store(v, vorneo.policy), ps: new Store(p, personal.policy) };
}

describe("two accounts in one process", () => {
  it("get their own file and their own media folder without Lumbung", async () => {
    const { env, v, p } = await twoAccounts();
    assert.notEqual(v.label, p.label);
    assert.match(v.label, /\/vorneo\/inbox\.db$/);
    assert.match(p.label, /\/personal\/inbox\.db$/);
    assert.match(objectStoreFor(env, vorneo).label, /\/vorneo\/media-store$/);
    assert.match(objectStoreFor(env, personal).label, /\/personal\/media-store$/);
    assert.equal(v.account, "vorneo");
    assert.equal(p.account, "personal");
  });

  it("get their own Lumbung database, bucket and token", () => {
    const env = {
      LUMBUNG_URL: "http://lumbung:4805/",
      [tokenEnvName("vorneo")]: "lmb_v",
      [tokenEnvName("personal")]: "lmb_p",
    };
    const v = dbConfigFor(env, vorneo);
    const p = dbConfigFor(env, personal);
    assert.equal(v.url, "http://lumbung:4805/libsql/vorneo-wa/main/");
    assert.equal(p.url, "http://lumbung:4805/libsql/wa-personal/main/");
    assert.equal(v.authToken, "lmb_v");
    assert.equal(p.authToken, "lmb_p");
    assert.equal(objectStoreFor(env, vorneo).label, "lumbung bucket vorneo-wa");
    assert.equal(objectStoreFor(env, personal).label, "lumbung bucket wa-personal");
    assert.equal(tokenEnvName("my-shop"), "LUMBUNG_TOKEN_MY_SHOP");
    assert.equal(lumbungToken({ LUMBUNG_TOKEN: "dev" }, "personal"), "dev", "a shared dev token is the last fallback");
  });

  it("never see each other's chats, messages, search hits or stats", async () => {
    const { v, p, vs, ps } = await twoAccounts();
    await vs.ingest("messages.upsert", upsert([text(dmPn(), "Rumah di Banjarbaru masih ada?", at("2026-11-13T01:00:00Z"), "Bu Rahmah")]), NOW);
    await ps.ingest("messages.upsert", upsert([text(key({ remoteJid: "6280000000777@s.whatsapp.net" }), "Jadi makan siang?", at("2026-11-13T02:00:00Z"), "Teman")]), NOW);

    const vList = await listChats(v, "vorneo", { tab: "all", now: NOW, limit: 50, cursor: null });
    const pList = await listChats(p, "personal", { tab: "all", now: NOW, limit: 50, cursor: null });
    assert.deepEqual(vList.chats.map((c) => c.lastPreview?.body), ["Rumah di Banjarbaru masih ada?"]);
    assert.deepEqual(pList.chats.map((c) => c.lastPreview?.body), ["Jadi makan siang?"]);

    // The other account's id against this database finds nothing, and so does this
    // account's id against the other database.
    assert.equal((await listChats(v, "personal", { tab: "all", now: NOW, limit: 50, cursor: null })).chats.length, 0);
    assert.equal(await getChat(p, "personal", vList.chats[0]!.id).then((c) => c?.lastPreview?.body), "Jadi makan siang?");
    assert.equal(await getChat(p, "vorneo", vList.chats[0]!.id), null);

    assert.equal((await search(v, "vorneo", "makan")).messages.length, 0);
    assert.equal((await search(p, "personal", "makan")).messages.length, 1);
    assert.equal((await search(p, "personal", "Banjarbaru")).messages.length, 0);

    assert.deepEqual(await counts(v, "vorneo", NOW), { unanswered: 1, snoozed: 0, all: 1 });
    assert.deepEqual(await counts(p, "personal", NOW), { unanswered: 1, snoozed: 0, all: 1 });
    assert.equal((await status(v, "vorneo", NOW)).totals.rawEvents, 1);
    assert.equal((await status(p, "personal", NOW)).totals.messages, 1);
    assert.equal((await status(p, "personal", NOW)).account.label, "personal");
    assert.equal((await stats(v, "vorneo", { days: 1, now: NOW })).totals.in, 1);
    assert.equal((await stats(p, "personal", { days: 1, now: NOW })).totals.in, 1);
  });

  it("keep their media apart, keyed by account", async () => {
    const { env } = await twoAccounts();
    const vo = objectStoreFor(env, vorneo);
    const po = objectStoreFor(env, personal);
    const k = mediaKey("vorneo", NOW, "a".repeat(64));
    await vo.put(k, "bytes", "text/plain");
    assert.equal((await vo.get(k)).status, 200);
    assert.equal((await po.get(k)).status, 404);
  });
});

describe("per-account policy at ingest (ADR 0005)", () => {
  it("drops group chats when groups are off, keeps DMs", async () => {
    const db = await freshDb("quiet");
    const store = new Store(db, { groups: false, media: "all" });
    await store.ingest(
      "messages.upsert",
      upsert([
        text(key({ remoteJid: GROUP, participant: "6280000000556@s.whatsapp.net" }), "Grup", at("2026-11-13T02:00:00Z")),
        text(dmPn(), "Halo", at("2026-11-13T02:01:00Z")),
      ]),
      NOW,
    );
    await store.ingest("groups.upsert", [{ id: GROUP, subject: "Arisan" }], NOW);
    const chats = await db.all<{ kind: string }>("SELECT kind FROM chats");
    assert.deepEqual(chats.map((c) => c.kind), ["dm"]);
    assert.equal(Number((await db.get<{ n: number }>("SELECT count(*) AS n FROM messages"))!.n), 1);
  });

  it("queues media at once with `all`", async () => {
    const db = await freshDb();
    const store = new Store(db, { groups: true, media: "all" });
    const r = await store.ingest("messages.upsert", upsert([image(dmPn(), "Foto", at("2026-11-13T02:00:00Z"))]), NOW);
    assert.equal(r.media.length, 1);
    assert.equal((await db.get<{ status: string }>("SELECT status FROM media"))!.status, "pending");
  });

  it("defers media with `on-demand` until someone asks, then puts it first in the queue", async () => {
    const db = await freshDb("personal");
    const store = new Store(db, { groups: true, media: "on-demand" });
    const r = await store.ingest("messages.upsert", upsert([image(dmPn(), "Foto", at("2026-11-13T02:00:00Z"))], "append"), NOW);
    assert.equal(r.media.length, 0, "nothing wakes the queue");
    const row = (await db.get<{ id: number; status: string; source: string | null; priority: number }>("SELECT id, status, source, priority FROM media"))!;
    assert.equal(row.status, "deferred");
    assert.ok(row.source, "the source is kept so it can be fetched later");
    assert.equal(row.priority, 1);
    assert.equal(await requestMedia(db, row.id), "pending");
    const after = (await db.get<{ status: string; priority: number }>("SELECT status, priority FROM media"))!;
    assert.deepEqual([after.status, Number(after.priority)], ["pending", 0]);
    assert.equal(await requestMedia(db, row.id), "pending", "asking twice changes nothing");
    assert.equal(await requestMedia(db, 9999), null);
  });

  it("keeps only the facts with `none`", async () => {
    const db = await freshDb();
    const store = new Store(db, { groups: true, media: "none" });
    await store.ingest("messages.upsert", upsert([image(dmPn(), "Foto", at("2026-11-13T02:00:00Z"))]), NOW);
    const row = (await db.get<{ id: number; status: string; source: string | null; kind: string }>("SELECT id, status, source, kind FROM media"))!;
    assert.deepEqual([row.status, row.source, row.kind], ["placeholder", null, "image"]);
    assert.equal(await requestMedia(db, row.id), "placeholder");
  });
});
