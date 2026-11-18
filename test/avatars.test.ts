import assert from "node:assert/strict";
import { describe, it } from "node:test";
import { Avatars, codeOf, fetchPicture, LIMITED_MS, REFRESH_MAX_MS, REFRESH_MIN_MS, RETRY_MS, YIELD_MS, type PictureRequest } from "../src/ingest/avatars.ts";
import { HOUR, Pacer } from "../src/ingest/pace.ts";
import { Store } from "../src/ingest/store.ts";
import type { ObjectStore } from "../src/shared/objects.ts";
import { freshDb } from "./db.ts";
import { at, CUSTOMER_LID, dmLid, dmPn, GROUP, key, OTHER_PN, text, upsert } from "./fixtures.ts";

/** 10:00 WITA on 17 Nov 2026, outside the pacer's quiet hours. */
const MORNING = Date.parse("2026-11-17T02:00:00Z");
const JPEG = new Uint8Array([0xff, 0xd8, 0xff, 0xe0, 1, 2, 3]);

/** Baileys' error for an `<error code>` answer to an iq. */
const waError = (code: number, text: string) => Object.assign(new Error(text), { data: code, output: { statusCode: 500 } });

async function harness(opts: { answer?: (jid: string) => Promise<string | undefined>; online?: boolean; backfillDone?: boolean } = {}) {
  const db = await freshDb();
  const store = new Store(db);
  const asked: string[] = [];
  const puts: Array<{ key: string; type: string; size: number }> = [];
  let clock = MORNING;
  const pacer = new Pacer();
  let wakes = 0;
  const backfill = { stepping: false, wake: () => void wakes++ };
  const objects: ObjectStore = {
    label: "fake",
    async put(key, body, type) {
      puts.push({ key, type, size: typeof body === "string" ? body.length : body.byteLength });
    },
    get: async () => new Response(null, { status: 404 }),
  };
  const request: PictureRequest = async (jid) => {
    asked.push(jid);
    return (opts.answer ?? (async () => "https://pps.whatsapp.net/v/t61/photo.jpg?oh=1&oe=2"))(jid);
  };
  const logs: string[] = [];
  const av = new Avatars({
    store,
    objects,
    account: "vorneo",
    pacer,
    backfill,
    request: () => (opts.online === false ? null : request),
    fetchPicture: async () => ({ bytes: JPEG, type: "image/jpeg" }),
    log: (m) => logs.push(m),
    now: () => clock,
    random: () => 0.5,
  });
  const chat = (jid: string) =>
    db.get<{ id: number; avatar_key: string | null; avatar_at: number | null; avatar_next_at: number }>(
      "SELECT id, avatar_key, avatar_at, avatar_next_at FROM chats WHERE jid = ?",
      [jid],
    );
  const finishBackfill = () => db.run("UPDATE chats SET backfill = 'done'");
  /** Every pending backfill chat waits out a retry until `ms` from now. */
  const backfillRetryIn = (ms: number) => db.run("UPDATE chats SET backfill_at = ? WHERE backfill = 'pending'", [clock + ms]);
  return {
    db,
    store,
    av,
    asked,
    puts,
    pacer,
    backfill,
    logs,
    chat,
    finishBackfill,
    backfillRetryIn,
    wakes: () => wakes,
    tick: (ms: number) => (clock += ms),
    now: () => clock,
  };
}

const pnChat = `6280000000101@s.whatsapp.net`;

describe("profile photos", () => {
  it("steps aside for a backfill chat that's due, and wakes the backfill to take the slot", async () => {
    const h = await harness();
    await h.store.ingest("messages.upsert", upsert([text(dmPn(), "halo", at("2026-11-16T02:00:00Z"))]));
    assert.deepEqual(await h.av.step(), { result: "backfill", wait: YIELD_MS });
    assert.equal(h.wakes(), 1);
    assert.equal(h.asked.length, 0);
  });

  it("holds while a backfill step is in flight, even with nothing due", async () => {
    const h = await harness();
    await h.store.ingest("messages.upsert", upsert([text(dmPn(), "halo", at("2026-11-16T02:00:00Z"))]));
    await h.finishBackfill();
    h.backfill.stepping = true;
    assert.deepEqual(await h.av.step(), { result: "backfill", wait: YIELD_MS });
    h.backfill.stepping = false;
    assert.equal((await h.av.step()).result, "stored");
    assert.equal(h.asked.length, 1);
  });

  it("takes the slots the backfill leaves idle while its chats wait out a retry", async () => {
    const h = await harness();
    await h.store.ingest("messages.upsert", upsert([text(dmPn(), "halo", at("2026-11-16T02:00:00Z"))]));
    await h.backfillRetryIn(30 * 60_000);
    assert.equal((await h.av.step()).result, "stored");
    assert.equal(h.wakes(), 0);
    // Once the retry is due, the backfill goes first again.
    h.tick(30 * 60_000);
    await h.db.run("UPDATE chats SET avatar_next_at = 0");
    assert.equal((await h.av.step()).result, "backfill");
    assert.equal(h.asked.length, 1);
  });

  it("over a day beside a backfill of 300 chats in retry: photos fill in, caps hold for both", async () => {
    const h = await harness();
    const msgs = Array.from({ length: 300 }, (_, i) =>
      text(key({ remoteJid: `62812${String(i).padStart(7, "0")}@s.whatsapp.net` }), "halo", at("2026-11-16T02:00:00Z") + i),
    );
    await h.store.ingest("messages.upsert", upsert(msgs));
    // A fake backfill: every 30 minutes it has 5 chats due and sends for each on the shared pace.
    const times: number[] = [];
    const end = MORNING + 24 * HOUR;
    let backfillSent = 0;
    while (h.now() < end) {
      await h.backfillRetryIn(30 * 60_000);
      const slotEnd = h.now() + 30 * 60_000;
      await h.db.run(
        "UPDATE chats SET backfill_at = 0 WHERE id IN (SELECT id FROM chats WHERE backfill = 'pending' ORDER BY id LIMIT 5)",
      );
      let due = 5;
      while (h.now() < slotEnd && h.now() < end) {
        if (due > 0 && h.pacer.wait(h.now()) === 0) {
          h.pacer.sent(h.now());
          times.push(h.now());
          backfillSent++;
          due--;
          if (due === 0) await h.backfillRetryIn(slotEnd - h.now());
          continue;
        }
        const before = h.asked.length;
        const { wait } = await h.av.step();
        if (h.asked.length > before) times.push(h.now());
        h.tick(Math.max(wait, 1));
      }
    }
    assert.ok(backfillSent > 50, `${backfillSent} backfill requests`);
    assert.ok(h.asked.length > 150, `${h.asked.length} photo lookups`);
    times.sort((a, b) => a - b);
    assert.ok(times.length <= 400);
    for (const t of times) assert.ok(times.filter((x) => x > t - HOUR && x <= t).length <= 40);
    for (let i = 1; i < times.length; i++) assert.ok(times[i]! - times[i - 1]! >= 40_000);
  });

  it("stores the photo by content hash and records the key, the time and a refresh 6 to 8 days out", async () => {
    const h = await harness();
    await h.store.ingest("messages.upsert", upsert([text(dmPn(), "halo", at("2026-11-16T02:00:00Z"))]));
    await h.finishBackfill();
    const { result, wait } = await h.av.step();
    assert.equal(result, "stored");
    assert.deepEqual(h.asked, [pnChat]);
    assert.equal(h.puts.length, 1);
    assert.match(h.puts[0]!.key, /^avatars\/vorneo\/[0-9a-f]{64}$/);
    assert.equal(h.puts[0]!.type, "image/jpeg");
    const row = (await h.chat(pnChat))!;
    assert.equal(row.avatar_key, h.puts[0]!.key);
    assert.equal(Number(row.avatar_at), MORNING);
    const next = Number(row.avatar_next_at) - MORNING;
    assert.ok(next >= REFRESH_MIN_MS && next <= REFRESH_MAX_MS, `refresh in ${next / HOUR} h`);
    // The pace sets the next gap: a random 40 to 100 s.
    assert.ok(wait >= 40_000 && wait < 100_000, `wait ${wait}`);

    // Nothing else is due until the refresh.
    h.tick(wait);
    assert.equal((await h.av.step()).result, "idle");
    h.tick(REFRESH_MAX_MS);
    assert.equal((await h.av.step()).result, "stored");
    assert.equal(h.asked.length, 2);
  });

  it("asks a DM under its LID when known, and a group under the group JID", async () => {
    const h = await harness();
    await h.store.ingest(
      "messages.upsert",
      upsert([
        text(dmLid(false, true), "pagi", at("2026-11-16T01:00:00Z")),
        text(key({ remoteJid: GROUP, participant: `${OTHER_PN}@s.whatsapp.net` }), "rapat", at("2026-11-16T03:00:00Z")),
      ]),
    );
    await h.finishBackfill();
    for (let i = 0; i < 2; i++) {
      const { wait } = await h.av.step();
      h.tick(wait);
    }
    // Newest chat first.
    assert.deepEqual(h.asked, [GROUP, `${CUSTOMER_LID}@lid`]);
  });

  it("records a hidden or missing photo as none, and doesn't ask again until the refresh", async () => {
    for (const answer of [async () => Promise.reject(waError(401, "not-authorized")), async () => Promise.reject(waError(404, "item-not-found")), async () => undefined]) {
      const h = await harness({ answer });
      await h.store.ingest("messages.upsert", upsert([text(dmPn(), "halo", at("2026-11-16T02:00:00Z"))]));
      await h.finishBackfill();
      const { result, wait } = await h.av.step();
      assert.equal(result, "none");
      const row = (await h.chat(pnChat))!;
      assert.equal(row.avatar_key, null);
      assert.equal(Number(row.avatar_at), MORNING);
      assert.ok(Number(row.avatar_next_at) - MORNING >= REFRESH_MIN_MS);
      h.tick(wait);
      assert.equal((await h.av.step()).result, "idle");
      assert.equal(h.puts.length, 0);
    }
  });

  it("keeps a stored photo when a refresh gets no answer, and tries again 12 hours later", async () => {
    let fail = false;
    const h = await harness({ answer: async () => (fail ? Promise.reject(Object.assign(new Error("Timed Out"), { output: { statusCode: 408 } })) : "https://pps.whatsapp.net/a.jpg") });
    await h.store.ingest("messages.upsert", upsert([text(dmPn(), "halo", at("2026-11-16T02:00:00Z"))]));
    await h.finishBackfill();
    await h.av.step();
    const stored = (await h.chat(pnChat))!.avatar_key;
    fail = true;
    h.tick(REFRESH_MAX_MS);
    assert.equal((await h.av.step()).result, "failed");
    const row = (await h.chat(pnChat))!;
    assert.equal(row.avatar_key, stored);
    assert.equal(Number(row.avatar_next_at), h.now() + RETRY_MS);
  });

  it("stops all lookups for 6 hours when WhatsApp says rate-overlimit", async () => {
    const h = await harness({ answer: async () => Promise.reject(waError(429, "rate-overlimit")) });
    await h.store.ingest(
      "messages.upsert",
      upsert([text(dmPn(), "halo", at("2026-11-16T02:00:00Z")), text(key({ remoteJid: `${OTHER_PN}@s.whatsapp.net` }), "x", at("2026-11-16T01:00:00Z"))]),
    );
    await h.finishBackfill();
    const first = await h.av.step();
    assert.deepEqual(first, { result: "limited", wait: LIMITED_MS });
    h.tick(HOUR);
    assert.equal((await h.av.step()).result, "limited");
    assert.equal(h.asked.length, 1);
  });

  it("does nothing while the socket is down", async () => {
    const h = await harness({ online: false });
    await h.store.ingest("messages.upsert", upsert([text(dmPn(), "halo", at("2026-11-16T02:00:00Z"))]));
    await h.finishBackfill();
    assert.equal((await h.av.step()).result, "offline");
    assert.equal(h.asked.length, 0);
  });

  it("shares the pace with the backfill: a history request just made holds the next photo", async () => {
    const h = await harness();
    await h.store.ingest("messages.upsert", upsert([text(dmPn(), "halo", at("2026-11-16T02:00:00Z"))]));
    await h.finishBackfill();
    h.pacer.sent(h.now()); // the backfill's last request
    const { result, wait } = await h.av.step();
    assert.equal(result, "paced");
    assert.ok(wait >= 40_000 && wait < 100_000);
    assert.equal(h.asked.length, 0);
  });

  it("over a day of 600 chats: at most 40 an hour, 400 a day, gaps of 40 s or more, nothing at night", async () => {
    const h = await harness();
    const msgs = Array.from({ length: 600 }, (_, i) =>
      text(key({ remoteJid: `62811${String(i).padStart(7, "0")}@s.whatsapp.net` }), "halo", at("2026-11-16T02:00:00Z") + i),
    );
    await h.store.ingest("messages.upsert", upsert(msgs));
    await h.finishBackfill();
    const times: number[] = [];
    const end = MORNING + 24 * HOUR;
    while (h.now() < end) {
      const before = h.asked.length;
      const { wait } = await h.av.step();
      if (h.asked.length > before) times.push(h.now());
      h.tick(Math.max(wait, 1));
    }
    assert.ok(times.length > 100 && times.length <= 400, `${times.length} lookups`);
    for (const t of times) assert.ok(times.filter((x) => x > t - HOUR && x <= t).length <= 40);
    for (let i = 1; i < times.length; i++) assert.ok(times[i]! - times[i - 1]! >= 40_000);
    for (const t of times) {
      const hour = new Date(t + 8 * HOUR).getUTCHours();
      assert.ok(hour >= 6 && hour < 23, `lookup at ${hour}:00 WITA`);
    }
  });
});

describe("fetchPicture", () => {
  const respond = (body: Uint8Array | null, headers: Record<string, string>, status = 200) =>
    (async () => new Response(body as unknown as ConstructorParameters<typeof Response>[0], { status, headers })) as unknown as typeof fetch;

  it("downloads a JPEG from WhatsApp's CDN with WhatsApp Web's origin", async () => {
    let sent: Headers | null = null;
    const f = (async (_u: URL, init: RequestInit) => {
      sent = new Headers(init.headers);
      return new Response(JPEG as unknown as ConstructorParameters<typeof Response>[0], { headers: { "content-type": "image/jpeg" } });
    }) as unknown as typeof fetch;
    const pic = await fetchPicture("https://pps.whatsapp.net/v/t61/x.jpg?oe=1", f);
    assert.equal(pic.type, "image/jpeg");
    assert.equal(pic.bytes.byteLength, JPEG.byteLength);
    assert.equal(sent!.get("origin"), "https://web.whatsapp.com");
  });

  it("refuses other hosts, non-images, errors and oversized photos", async () => {
    const ok = respond(JPEG, { "content-type": "image/jpeg" });
    await assert.rejects(fetchPicture("https://evil.example/x.jpg", ok), /not a WhatsApp photo URL/);
    await assert.rejects(fetchPicture("http://pps.whatsapp.net/x.jpg", ok), /not a WhatsApp photo URL/);
    await assert.rejects(fetchPicture("https://pps.whatsapp.net.evil.example/x.jpg", ok), /not a WhatsApp photo URL/);
    await assert.rejects(fetchPicture("https://pps.whatsapp.net/x", respond(JPEG, { "content-type": "text/html" })), /not an image/);
    await assert.rejects(fetchPicture("https://pps.whatsapp.net/x", respond(null, {}, 403)), /HTTP 403/);
    await assert.rejects(fetchPicture("https://pps.whatsapp.net/x", respond(new Uint8Array(20), { "content-type": "image/jpeg" }), 10), /too big/);
  });

  it("reads WhatsApp's error code from Baileys' errors", () => {
    assert.equal(codeOf(waError(401, "not-authorized")), 401);
    assert.equal(codeOf({ output: { statusCode: 408 } }), 408);
    assert.equal(codeOf({ output: { statusCode: 500 } }), null);
    assert.equal(codeOf(new Error("x")), null);
  });
});
