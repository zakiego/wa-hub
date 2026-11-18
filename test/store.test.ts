import assert from "node:assert/strict";
import { describe, it } from "node:test";
import type { Db } from "../src/shared/db.ts";
import { Store, TX_MESSAGES } from "../src/ingest/store.ts";
import { replayAll } from "../src/ingest/replay.ts";
import { freshDb } from "./db.ts";
import {
  CUSTOMER_LID,
  CUSTOMER_PN,
  GROUP,
  OTHER_PN,
  at,
  dmLid,
  dmPn,
  edit,
  historySet,
  image,
  key,
  reaction,
  revoke,
  text,
  upsert,
  voice,
} from "./fixtures.ts";

const NOW = Date.parse("2026-11-13T05:00:00Z");

async function fresh() {
  const db = await freshDb();
  return { db, store: new Store(db) };
}

type Chat = {
  id: number;
  kind: string;
  jid: string;
  wa_id: string | null;
  lid: string | null;
  needs_reply: number;
  awaiting_since: number | null;
  unanswered_count: number;
  state: string;
  last_direction: string | null;
};

const chats = (db: Db) => db.all<Chat>("SELECT * FROM chats ORDER BY id");
const onlyChat = async (db: Db) => {
  const all = await chats(db);
  assert.equal(all.length, 1, `expected one chat, got ${all.length}`);
  return all[0]!;
};

describe("needs-reply state", () => {
  it("an inbound message waits, the echo of a reply clears it", async () => {
    const { db, store } = await fresh();
    const t1 = at("2026-11-13T01:00:00Z");
    await store.ingest("messages.upsert", upsert([text(dmPn(), "Rumah di Banjarbaru masih ada?", t1)]), NOW);
    await store.ingest("messages.upsert", upsert([text(dmPn(), "Harga nego?", t1 + 60)]), NOW);
    let c = await onlyChat(db);
    assert.equal(c.needs_reply, 1);
    assert.equal(c.awaiting_since, t1 * 1000);
    assert.equal(c.unanswered_count, 2);

    await store.ingest("messages.upsert", upsert([text(dmPn(true), "Masih, Pak. Bisa survei besok?", t1 + 600)]), NOW);
    c = await onlyChat(db);
    assert.equal(c.needs_reply, 0);
    assert.equal(c.awaiting_since, null);
    assert.equal(c.unanswered_count, 0);
    assert.equal(c.last_direction, "out");
  });

  it("an echo older than the waiting message doesn't clear it (out of order)", async () => {
    const { db, store } = await fresh();
    const t = at("2026-11-13T01:00:00Z");
    await store.ingest("messages.upsert", upsert([text(dmPn(), "Halo", t + 300)]), NOW);
    // A reply sent before that message, delivered late.
    await store.ingest("messages.upsert", upsert([text(dmPn(true), "Selamat pagi", t)]), NOW);
    const c = await onlyChat(db);
    assert.equal(c.needs_reply, 1);
    assert.equal(c.awaiting_since, (t + 300) * 1000);
  });

  it("a late echo answers only what came before it", async () => {
    const { db, store } = await fresh();
    const t = at("2026-11-13T01:00:00Z");
    await store.ingest("messages.upsert", upsert([text(dmPn(), "Pertanyaan 1", t)]), NOW);
    await store.ingest("messages.upsert", upsert([text(dmPn(), "Pertanyaan 3", t + 300)]), NOW);
    await store.ingest("messages.upsert", upsert([text(dmPn(true), "Jawaban 2", t + 120)]), NOW);
    const c = await onlyChat(db);
    assert.equal(c.needs_reply, 1);
    assert.equal(c.awaiting_since, (t + 300) * 1000);
    assert.equal(c.unanswered_count, 1);
  });

  it("history replay lands on the right state, whatever order the chunk came in", async () => {
    const { db, store } = await fresh();
    const t = at("2026-10-01T02:00:00Z");
    const history = historySet(
      [
        text(dmPn(), "Ada tanah di Liang Anggang?", t),
        text(dmPn(true), "Ada, Pak, 2 kavling", t + 100),
        text(dmPn(), "Kirim lokasinya", t + 200),
        text(key({ remoteJid: `${OTHER_PN}@s.whatsapp.net` }), "Terima kasih", t + 50),
        text(key({ remoteJid: `${OTHER_PN}@s.whatsapp.net`, fromMe: true }), "Sama-sama", t + 60),
      ],
      { isLatest: true, progress: 100 },
    );
    await store.ingest("messaging-history.set", history, NOW);
    const [a, b] = (await chats(db));
    assert.equal(a!.wa_id, CUSTOMER_PN);
    assert.equal(a!.needs_reply, 1);
    assert.equal(a!.awaiting_since, (t + 200) * 1000);
    assert.equal(b!.wa_id, OTHER_PN);
    assert.equal(b!.needs_reply, 0);
    const acct = (await db.get("SELECT history_sync, history_messages FROM accounts")) as { history_sync: string; history_messages: number };
    assert.equal(acct.history_sync, "done");
    assert.equal(acct.history_messages, 5);
    const origins = (await db.all("SELECT DISTINCT origin FROM messages")) as Array<{ origin: string }>;
    assert.deepEqual(origins.map((o) => o.origin), ["history"]);
  });

  it("a new inbound reopens a chat marked done; an old one from history doesn't", async () => {
    const { db, store } = await fresh();
    const t = at("2026-11-13T01:00:00Z");
    await store.ingest("messages.upsert", upsert([text(dmPn(), "Ok makasih", t)]), NOW);
    const doneAt = (t + 60) * 1000;
    await db.run("UPDATE chats SET state = 'done', state_at = ?", [doneAt]);

    await store.ingest("messages.upsert", upsert([text(dmPn(), "Pesan lama", t - 3600)], "append"), NOW);
    assert.equal((await onlyChat(db)).state, "done");

    await store.ingest("messages.upsert", upsert([text(dmPn(), "Eh, satu lagi", t + 120)]), NOW);
    const c = await onlyChat(db);
    assert.equal(c.state, "open");
    assert.equal(c.needs_reply, 1);
  });

  it("snoozed chats keep their snooze when a message arrives", async () => {
    const { db, store } = await fresh();
    const t = at("2026-11-13T01:00:00Z");
    await store.ingest("messages.upsert", upsert([text(dmPn(), "Halo", t)]), NOW);
    await db.run("UPDATE chats SET state = 'snoozed', state_at = ?, snoozed_until = ?", [(t + 10) * 1000, (t + 7200) * 1000]);
    await store.ingest("messages.upsert", upsert([text(dmPn(), "Halo lagi", t + 60)]), NOW);
    const c = await onlyChat(db);
    assert.equal(c.state, "snoozed");
    assert.equal(c.unanswered_count, 2);
  });

  it("groups are stored but never wait for a reply", async () => {
    const { db, store } = await fresh();
    const t = at("2026-11-13T01:00:00Z");
    await store.ingest(
      "messages.upsert",
      upsert([text(key({ remoteJid: GROUP, participant: `${CUSTOMER_LID}@lid`, participantAlt: `${CUSTOMER_PN}@s.whatsapp.net` }), "Info rumah subsidi", t)]),
      NOW,
    );
    const c = await onlyChat(db);
    assert.equal(c.kind, "group");
    assert.equal(c.needs_reply, 0);
    const m = (await db.get("SELECT sender_jid FROM messages")) as { sender_jid: string };
    assert.equal(m.sender_jid, `${CUSTOMER_LID}@lid`);
    // The participant's pair is learned from the key.
    const map = (await db.get("SELECT pn FROM lid_map WHERE lid = ?", [CUSTOMER_LID])) as { pn: string };
    assert.equal(map.pn, CUSTOMER_PN);
  });

  it("a customer's reaction doesn't wait; the business's reaction answers", async () => {
    const { db, store } = await fresh();
    const t = at("2026-11-13T01:00:00Z");
    const q = dmPn(true);
    await store.ingest("messages.upsert", upsert([text(q, "Ini fotonya", t)]), NOW);
    await store.ingest("messages.upsert", upsert([reaction(dmPn(), q.id, "👍", t + 30)]), NOW);
    assert.equal((await onlyChat(db)).needs_reply, 0);

    const ask = dmPn();
    await store.ingest("messages.upsert", upsert([text(ask, "Lokasinya di mana?", t + 60)]), NOW);
    assert.equal((await onlyChat(db)).needs_reply, 1);
    await store.ingest("messages.upsert", upsert([reaction(dmPn(true), ask.id, "🙏", t + 90)]), NOW);
    assert.equal((await onlyChat(db)).needs_reply, 0);
  });

  it("a revoked inbound message no longer waits, and stays visible", async () => {
    const { db, store } = await fresh();
    const t = at("2026-11-13T01:00:00Z");
    const k = dmPn();
    await store.ingest("messages.upsert", upsert([text(k, "Salah kirim", t)]), NOW);
    await store.ingest("messages.upsert", upsert([revoke(dmPn(), k.id, t + 20)]), NOW);
    const c = await onlyChat(db);
    assert.equal(c.needs_reply, 0);
    const m = (await db.get("SELECT body, revoked_at FROM messages")) as { body: string; revoked_at: number };
    assert.equal(m.body, "Salah kirim");
    assert.equal(m.revoked_at, (t + 20) * 1000);
  });
});

describe("LID addressing", () => {
  it("a LID chat with remoteJidAlt goes straight to the phone chat", async () => {
    const { db, store } = await fresh();
    const t = at("2026-11-13T01:00:00Z");
    await store.ingest("messages.upsert", upsert([text(dmPn(), "Dari nomor", t)]), NOW);
    await store.ingest("messages.upsert", upsert([text(dmLid(false, true), "Dari LID", t + 10)]), NOW);
    const c = await onlyChat(db);
    assert.equal(c.wa_id, CUSTOMER_PN);
    assert.equal(c.lid, CUSTOMER_LID);
    assert.equal(c.jid, `${CUSTOMER_PN}@s.whatsapp.net`);
  });

  it("a LID chat folds into the phone chat when the mapping arrives late", async () => {
    const { db, store } = await fresh();
    const t = at("2026-11-13T01:00:00Z");
    await store.ingest("messages.upsert", upsert([text(dmLid(), "Pesan via LID", t)]), NOW);
    await store.ingest("messages.upsert", upsert([text(dmPn(true), "Balasan ke nomor", t + 60)]), NOW);
    assert.equal((await chats(db)).length, 2);
    await db.run("UPDATE chats SET state = 'done', state_at = ? WHERE lid = ?", [NOW, CUSTOMER_LID]);

    await store.ingest("lid-mapping.update", { lid: `${CUSTOMER_LID}@lid`, pn: `${CUSTOMER_PN}@s.whatsapp.net` }, NOW);
    const c = await onlyChat(db);
    assert.equal(c.wa_id, CUSTOMER_PN);
    assert.equal(c.lid, CUSTOMER_LID);
    assert.equal(c.needs_reply, 0, "the reply on the phone chat answers the LID message");
    assert.equal(c.state, "done", "the newer triage state survives the merge");
    const n = (await db.get("SELECT count(*) AS n FROM messages WHERE chat_id = ?", [c.id])) as { n: number };
    assert.equal(n.n, 2);
  });

  it("a LID-only chat becomes a phone chat when its number turns up", async () => {
    const { db, store } = await fresh();
    await store.ingest("messages.upsert", upsert([text(dmLid(), "Halo", at("2026-11-13T01:00:00Z"))]), NOW);
    assert.equal((await onlyChat(db)).jid, `${CUSTOMER_LID}@lid`);
    await store.ingest("contacts.upsert", [{ id: `${CUSTOMER_LID}@lid`, phoneNumber: `${CUSTOMER_PN}@s.whatsapp.net`, name: "Pak Uji (kontak HP)" }], NOW);
    const c = await onlyChat(db);
    assert.equal(c.jid, `${CUSTOMER_PN}@s.whatsapp.net`);
    const contact = (await db.get("SELECT saved_name, profile_name FROM contacts WHERE wa_id = ?", [CUSTOMER_PN])) as {
      saved_name: string;
      profile_name: string;
    };
    assert.equal(contact.saved_name, "Pak Uji (kontak HP)");
  });
});

describe("edits, media, idempotency and replay", () => {
  it("an edit keeps the original, even when it arrives before its target", async () => {
    const { db, store } = await fresh();
    const t = at("2026-11-13T01:00:00Z");
    const k = dmPn();
    await store.ingest("messages.upsert", upsert([edit(dmPn(), k.id, "Harga 450 juta", t + 30)]), NOW);
    await store.ingest("messages.upsert", upsert([text(k, "Harga 405 juta", t)]), NOW);
    const m = (await db.get("SELECT body, original_body, edited_at FROM messages")) as {
      body: string;
      original_body: string;
      edited_at: number;
    };
    assert.equal(m.body, "Harga 450 juta");
    assert.equal(m.original_body, "Harga 405 juta");
    assert.equal(m.edited_at, (t + 30) * 1000);
    const pending = (await db.get("SELECT count(*) AS n FROM pending_patches")) as { n: number };
    assert.equal(pending.n, 0);
    // Applying the same edit again through messages.update changes nothing.
    await store.ingest(
      "messages.update",
      [{ key: k, update: { message: { editedMessage: { message: { conversation: "Harga 450 juta" } } }, messageTimestamp: t + 30 } }],
      NOW,
    );
    const again = (await db.get("SELECT original_body FROM messages")) as { original_body: string };
    assert.equal(again.original_body, "Harga 405 juta");
  });

  it("search follows edits", async () => {
    const { db, store } = await fresh();
    const t = at("2026-11-13T01:00:00Z");
    const k = dmPn();
    await store.ingest("messages.upsert", upsert([text(k, "Rumah dijual di Landasan Ulin", t)]), NOW);
    await store.ingest("messages.upsert", upsert([edit(dmPn(), k.id, "Ruko disewakan di Landasan Ulin", t + 5)]), NOW);
    const hits = async (q: string) => (await db.get<{ n: number }>("SELECT count(*) AS n FROM messages_fts WHERE messages_fts MATCH ?", [q]))!.n;
    assert.equal(await hits("ruko"), 1);
    assert.equal(await hits("rumah"), 0);
  });

  it("media rows queue with live first, voice notes flagged", async () => {
    const { db, store } = await fresh();
    const t = at("2026-11-13T01:00:00Z");
    await store.ingest("messages.upsert", upsert([image(dmPn(), "Tampak depan", t - 86400)], "append"), NOW);
    await store.ingest("messages.upsert", upsert([voice(dmPn(), t)]), NOW);
    const rows = (await db.all("SELECT kind, priority, voice_note, status, bytes FROM media ORDER BY priority")).map((r) => ({ ...r }));
    assert.deepEqual(rows, [
      { kind: "audio", priority: 0, voice_note: 1, status: "pending", bytes: 22100 },
      { kind: "image", priority: 1, voice_note: 0, status: "pending", bytes: 48213 },
    ]);
  });

  it("the same message twice is one row", async () => {
    const { db, store } = await fresh();
    const msg = text(dmPn(), "Halo", at("2026-11-13T01:00:00Z"));
    await store.ingest("messages.upsert", upsert([msg]), NOW);
    await store.ingest("messages.upsert", upsert([msg], "append"), NOW);
    await store.ingest("messaging-history.set", historySet([msg]), NOW);
    const n = (await db.get("SELECT count(*) AS n FROM messages")) as { n: number };
    assert.equal(n.n, 1);
    assert.equal((await onlyChat(db)).unanswered_count, 1);
  });

  it("statuses and newsletters are skipped", async () => {
    const { db, store } = await fresh();
    const t = at("2026-11-13T01:00:00Z");
    await store.ingest("messages.upsert", upsert([text(key({ remoteJid: "status@broadcast" }), "story", t)]), NOW);
    await store.ingest("messages.upsert", upsert([text(key({ remoteJid: "1203630000@newsletter" }), "news", t)]), NOW);
    assert.equal((await chats(db)).length, 0);
  });

  it("replaying raw_events into a fresh file rebuilds the same inbox", async () => {
    const { db, store } = await fresh();
    const t = at("2026-11-13T01:00:00Z");
    const k = dmLid();
    await store.ingest("messages.upsert", upsert([text(k, "Via LID", t)]), NOW);
    await store.ingest("messages.upsert", upsert([edit(dmLid(), k.id, "Via LID (diedit)", t + 5)]), NOW);
    await store.ingest("lid-mapping.update", { lid: `${CUSTOMER_LID}@lid`, pn: `${CUSTOMER_PN}@s.whatsapp.net` }, NOW);
    await store.ingest("messages.upsert", upsert([text(dmPn(true), "Siap", t + 60)]), NOW);

    const target = await freshDb();
    const count = await replayAll(db, target);
    assert.equal(count, 4);
    const pick = (d: Db) => d.all("SELECT jid, needs_reply, unanswered_count FROM chats");
    assert.deepEqual(await pick(target), await pick(db));
    const body = await target.get("SELECT body, original_body FROM messages ORDER BY sent_at LIMIT 1");
    assert.deepEqual(body, { body: "Via LID (diedit)", original_body: "Via LID" });
  });

  it(`a big history chunk lands in transactions of ${TX_MESSAGES}, and replays as a no-op`, async () => {
    const { db, store } = await fresh();
    const t = at("2026-10-01T02:00:00Z");
    let txs = 0;
    const open = db.client.transaction.bind(db.client);
    db.client.transaction = ((mode) => {
      txs++;
      return open(mode);
    }) as typeof db.client.transaction;
    const history = historySet(
      Array.from({ length: 250 }, (_, i) => text(dmPn(i % 5 === 4), `#${i}`, t + i)),
      { contacts: [{ id: `${CUSTOMER_PN}@s.whatsapp.net`, name: "Pak Uji" }], isLatest: true },
    );

    const first = await store.ingest("messaging-history.set", history, NOW);
    assert.equal(first.inserted, 250);
    assert.equal(txs, Math.ceil(250 / TX_MESSAGES));
    const n = async () => (await db.get<{ n: number }>("SELECT count(*) AS n FROM messages"))!.n;
    assert.equal(await n(), 250);
    const c = await onlyChat(db);
    assert.equal(c.last_direction, "out", "the chat is derived from the last chunk too");
    const contact = await db.get<{ saved_name: string }>("SELECT saved_name FROM contacts WHERE wa_id = ?", [CUSTOMER_PN]);
    assert.equal(contact?.saved_name, "Pak Uji");

    const again = await store.ingest("messaging-history.set", history, NOW);
    assert.equal(again.inserted, 0);
    assert.equal(again.skipped, 250);
    assert.equal(await n(), 250);
    const raw = await db.all<{ processed_at: number | null }>("SELECT processed_at FROM raw_events");
    assert.equal(raw.length, 2);
    assert.ok(raw.every((r) => r.processed_at != null));
  });

  it("events fired without waiting apply one at a time, in arrival order", async () => {
    const { db, store } = await fresh();
    const t = at("2026-11-13T01:00:00Z");
    const k = dmLid();
    // Not awaited, as Baileys fires them: the LID chat must exist before the
    // mapping folds it, and the reply must land after both.
    void store.ingest("messages.upsert", upsert([text(k, "Via LID", t)]), NOW);
    void store.ingest("messages.upsert", upsert([text(dmPn(), "Via nomor", t + 10)]), NOW);
    void store.ingest("lid-mapping.update", { lid: `${CUSTOMER_LID}@lid`, pn: `${CUSTOMER_PN}@s.whatsapp.net` }, NOW);
    void store.ingest("messages.upsert", upsert([text(dmPn(true), "Siap", t + 60)]), NOW);
    await store.idle();
    const c = await onlyChat(db);
    assert.equal(c.wa_id, CUSTOMER_PN);
    assert.equal(c.needs_reply, 0);
    const ids = await db.all<{ id: number }>("SELECT id FROM raw_events ORDER BY id");
    assert.equal(ids.length, 4);
  });
});
