import assert from "node:assert/strict";
import { EventEmitter } from "node:events";
import { readdirSync, readFileSync, statSync } from "node:fs";
import { join } from "node:path";
import { describe, it } from "node:test";
import { Backoff, BASE_MS, CAP_MS, MAX_PER_HOUR } from "../src/ingest/backoff.ts";
import { Ingestor, MAX_PAIRING_ATTEMPTS, type SocketLike } from "../src/ingest/ingestor.ts";
import { MediaQueue } from "../src/ingest/media.ts";
import { Store } from "../src/ingest/store.ts";
import type { ObjectStore } from "../src/shared/objects.ts";
import { freshDb } from "./db.ts";
import { at, dmPn, historySet, image, text, upsert } from "./fixtures.ts";

class FakeSocket extends EventEmitter {
  get ev() {
    return this;
  }
  user = { id: "6280000000001:7@s.whatsapp.net", lid: "190000000000001:7@lid" };
  authState = { creds: { registered: true as boolean } };
  ended = 0;
  codes: string[] = [];
  async requestPairingCode(n: string) {
    this.codes.push(n);
    return "ABCD-EFGH";
  }
  end() {
    this.ended++;
  }
}

async function harness(opts: { registered?: boolean; pairNumber?: string | null } = {}) {
  const backfill = { answered: 0, woke: 0 };
  const db = await freshDb();
  const store = new Store(db);
  const sockets: FakeSocket[] = [];
  const timers: Array<{ fn: () => void; ms: number }> = [];
  const logs: string[] = [];
  let woke = 0;
  let cleared = 0;
  let clock = Date.parse("2026-11-13T02:00:00Z");
  const ing = new Ingestor({
    store,
    media: { wake: () => woke++ },
    backfill: { answered: () => backfill.answered++, wake: () => backfill.woke++ },
    makeSocket: async () => {
      const s = new FakeSocket();
      s.authState.creds.registered = opts.registered ?? true;
      sockets.push(s);
      return s as unknown as SocketLike;
    },
    clearAuth: async () => {
      cleared++;
    },
    pairNumber: opts.pairNumber === undefined ? "6280000000001" : opts.pairNumber,
    log: (m) => logs.push(m),
    now: () => clock,
    setTimer: (fn, ms) => timers.push({ fn, ms }),
    backoff: new Backoff(() => 0.5),
  });
  const close = (code: number) =>
    sockets.at(-1)!.emit("connection.update", { connection: "close", lastDisconnect: { error: { output: { statusCode: code } } } });
  return {
    db,
    ing,
    backfill,
    sockets,
    timers,
    logs,
    close,
    woke: () => woke,
    cleared: () => cleared,
    tick: (ms: number) => (clock += ms),
    health: async () => (await db.get<{ socket: string; detail: string | null; heartbeat_at: number | null }>("SELECT socket, detail, heartbeat_at FROM health"))!,
    /** Lets the fake socket's handlers run and the store drain what they queued. */
    settle: async () => {
      for (let i = 0; i < 5; i++) {
        await new Promise((r) => setImmediate(r));
        await store.idle();
      }
    },
  };
}


describe("socket lifecycle", () => {
  it("records open, stores events and wakes the media queue", async () => {
    const h = await harness();
    await h.ing.connect();
    h.sockets[0]!.emit("connection.update", { connection: "open" });
    await h.settle();
    assert.equal((await h.health()).socket, "open");
    h.sockets[0]!.emit("messages.upsert", upsert([image(dmPn(), "Foto", at("2026-11-13T01:00:00Z"))]));
    await h.settle();
    assert.equal(h.woke(), 1);
    const acct = (await h.db.get("SELECT me_wa_id, me_lid FROM accounts")) as Record<string, string>;
    assert.equal(acct.me_wa_id, "6280000000001");
    assert.equal(acct.me_lid, "190000000000001");
  });

  it("hands the backfill a requester only while open, and tells it when an on-demand page is stored", async () => {
    const h = await harness();
    await h.ing.connect();
    assert.equal(h.ing.historyRequest(), null);
    const asked: unknown[] = [];
    (h.sockets[0] as unknown as { fetchMessageHistory: unknown }).fetchMessageHistory = async (...a: unknown[]) => asked.push(a);
    h.sockets[0]!.emit("connection.update", { connection: "open" });
    await h.settle();
    assert.equal(h.backfill.woke, 1);
    await h.ing.historyRequest()!(50, { remoteJid: "x@lid", fromMe: false, id: "A" }, 1);
    assert.equal(asked.length, 1);

    h.sockets[0]!.emit("messaging-history.set", historySet([text(dmPn(), "lama", at("2026-10-01T01:00:00Z"))], { syncType: 2 }));
    await h.settle();
    assert.equal(h.backfill.answered, 0);
    h.sockets[0]!.emit("messaging-history.set", historySet([text(dmPn(), "lebih lama", at("2026-09-01T01:00:00Z"))], { syncType: 6 }));
    await h.settle();
    assert.equal(h.backfill.answered, 1);

    h.close(428);
    await h.settle();
    assert.equal(h.ing.historyRequest(), null);
  });

  it("hands the photo loop a preview-size lookup only while open", async () => {
    const h = await harness();
    await h.ing.connect();
    const asked: unknown[][] = [];
    (h.sockets[0] as unknown as { profilePictureUrl: unknown }).profilePictureUrl = async (...a: unknown[]) => {
      asked.push(a);
      return "https://pps.whatsapp.net/x.jpg";
    };
    assert.equal(h.ing.pictureRequest(), null);
    h.sockets[0]!.emit("connection.update", { connection: "open" });
    await h.settle();
    assert.equal(await h.ing.pictureRequest()!("190000000000101@lid"), "https://pps.whatsapp.net/x.jpg");
    assert.deepEqual(asked, [["190000000000101@lid", "preview", 30_000]]);
    h.close(428);
    await h.settle();
    assert.equal(h.ing.pictureRequest(), null);
  });

  for (const code of [401, 403, 440]) {
    it(`parks on ${code} and never redials`, async () => {
      const h = await harness();
      await h.ing.connect();
      h.sockets[0]!.emit("connection.update", { connection: "open" });
      await h.settle();
      h.close(code);
      await h.settle();
      assert.equal(h.ing.state, "parked");
      assert.equal((await h.health()).socket, "parked");
      assert.equal(h.timers.length, 0);
      assert.equal(h.sockets[0]!.ended, 1);
      // Events from the old socket after parking are ignored.
      h.sockets[0]!.emit("messages.upsert", upsert([text(dmPn(), "late", at("2026-11-13T01:00:00Z"))]));
      await h.settle();
      assert.equal((await h.db.get<{ n: number }>("SELECT count(*) AS n FROM messages"))!.n, 0);
    });
  }

  it("redials with backoff on an ordinary close", async () => {
    const h = await harness();
    await h.ing.connect();
    h.close(428);
    await h.settle();
    assert.equal(h.ing.state, "closed");
    assert.equal(h.timers.length, 1);
    assert.equal(h.timers[0]!.ms, BASE_MS);
    assert.match((await h.health()).detail!, /reconnecting in 5 s/);
    h.timers[0]!.fn();
    await h.settle();
    assert.equal(h.sockets.length, 2);
  });

  it("asks for a pairing code once per socket, and parks after repeated failed pairings", async () => {
    const h = await harness({ registered: false });
    await h.ing.connect();
    h.sockets[0]!.emit("connection.update", { qr: "2@xyz" });
    h.sockets[0]!.emit("connection.update", { qr: "2@xyz2" });
    await h.settle();
    assert.deepEqual(h.sockets[0]!.codes, ["6280000000001"]);
    assert.ok(h.logs.some((l) => l.includes("PAIRING CODE") && l.includes("ABCD-EFGH")));

    for (let i = 0; i <= MAX_PAIRING_ATTEMPTS; i++) {
      h.close(401);
      await h.settle();
      if (h.ing.state === "parked") break;
      h.timers.at(-1)!.fn();
      await h.settle();
    }
    assert.equal(h.ing.state, "parked");
    assert.equal(h.cleared(), MAX_PAIRING_ATTEMPTS);
  });

  it("parks instead of showing a QR when no pair number is set", async () => {
    const h = await harness({ registered: false, pairNumber: null });
    await h.ing.connect();
    h.sockets[0]!.emit("connection.update", { qr: "2@xyz" });
    await h.settle();
    assert.equal(h.ing.state, "parked");
    assert.match((await h.health()).detail!, /WA_PAIR_NUMBER/);
  });

  it("never writes a heartbeat on start; the timer's beat writes one", async () => {
    const h = await harness();
    await h.ing.connect();
    assert.equal((await h.db.get("SELECT heartbeat_at FROM health")), undefined);
    await h.ing.heartbeat();
    assert.ok((await h.health()).heartbeat_at);
  });
});

describe("backoff", () => {
  it("grows from 5 s to a 10 min cap", async () => {
    const b = new Backoff(() => 0.999);
    const waits = Array.from({ length: 12 }, (_, i) => b.next(i * 10 * 3_600_000));
    assert.equal(waits[0], BASE_MS);
    assert.ok(waits.every((w) => w <= CAP_MS));
    assert.ok(waits.at(-1)! >= CAP_MS - 1000);
  });

  it("never dials more than MAX_PER_HOUR times in a rolling hour", async () => {
    const b = new Backoff(() => 0);
    let now = 0;
    const dials: number[] = [];
    for (let i = 0; i < 20; i++) {
      now += b.next(now);
      dials.push(now);
    }
    for (const d of dials) {
      const inHour = dials.filter((x) => x >= d && x < d + 3_600_000).length;
      assert.ok(inHour <= MAX_PER_HOUR, `${inHour} dials in an hour`);
    }
  });

  it("a stable connection resets the backoff", async () => {
    const b = new Backoff(() => 0.999);
    for (let i = 0; i < 6; i++) b.next(i * 3_600_000);
    b.opened(0, 11 * 60_000);
    assert.ok(b.next(100 * 3_600_000) < BASE_MS * 2);
  });
});

describe("media queue", () => {
  async function setup(download: (m: unknown) => Promise<Uint8Array>) {
    const db = await freshDb();
    const store = new Store(db);
    const puts: Array<{ key: string; type: string; size: number }> = [];
    const objects: ObjectStore = {
      label: "fake",
      async put(key, body, type) {
        puts.push({ key, type, size: typeof body === "string" ? body.length : body.byteLength });
      },
      get: async () => new Response(null, { status: 404 }),
    };
    const q = new MediaQueue({ db, objects, download, account: "vorneo", log: () => {} });
    return { db, store, q, puts };
  }

  it("stores bytes under their hash and drops the kept source", async () => {
    const { db, store, q, puts } = await setup(async () => new Uint8Array([9, 9, 9]));
    await store.ingest("messages.upsert", upsert([image(dmPn(), null, at("2026-11-13T01:00:00Z"))]));
    assert.equal(await q.runOnce(), 0);
    const row = (await db.get("SELECT status, object_key, source, bytes FROM media")) as Record<string, unknown>;
    assert.equal(row.status, "stored");
    assert.equal(row.source, null);
    assert.equal(row.bytes, 3);
    assert.match(String(row.object_key), /^media\/vorneo\/2026\/11\/[0-9a-f]{64}$/);
    assert.deepEqual(puts, [{ key: row.object_key, type: "image/jpeg", size: 3 }]);
    assert.equal(await q.runOnce(), null);
  });

  it("media gone from the CDN becomes a placeholder; other errors retry, then fail", async () => {
    let status = 410;
    const { db, store, q } = await setup(async () => {
      throw Object.assign(new Error("gone"), { status });
    });
    await store.ingest("messages.upsert", upsert([image(dmPn(), null, at("2026-11-13T01:00:00Z"))]));
    await q.runOnce();
    assert.equal((await db.get<{ status: string }>("SELECT status FROM media"))!.status, "placeholder");

    status = 500;
    await store.ingest("messages.upsert", upsert([image(dmPn(), null, at("2026-11-13T01:01:00Z"))]));
    let now = Date.now();
    for (let i = 0; i < 10; i++) {
      await q.runOnce(now);
      now += 24 * 3_600_000;
    }
    const last = (await db.get("SELECT status, attempts FROM media ORDER BY id DESC")) as { status: string; attempts: number };
    assert.equal(last.status, "failed");
    assert.equal(last.attempts, 6);
  });
});

describe("read-only rule", () => {
  // Socket methods that write to WhatsApp. None may appear anywhere in src/.
  const BANNED = [
    "sendMessage",
    "readMessages",
    "sendReceipt",
    "sendReceipts",
    "sendPresenceUpdate",
    "presenceSubscribe",
    "chatModify",
    "relayMessage",
    "sendMessageAck",
    "groupCreate",
    "groupParticipantsUpdate",
    "updateProfileStatus",
    "updateProfileName",
    "updateProfilePicture",
    "removeProfilePicture",
    "updateBlockStatus",
    "rejectCall",
    "star",
    "newsletterFollow",
  ];

  function files(dir: string): string[] {
    return readdirSync(dir).flatMap((f) => {
      const p = join(dir, f);
      return statSync(p).isDirectory() ? files(p) : p.endsWith(".ts") ? [p] : [];
    });
  }

  it("no source file calls a WhatsApp write method", async () => {
    const root = join(import.meta.dirname, "..", "src");
    const hits: string[] = [];
    for (const f of files(root)) {
      const src = readFileSync(f, "utf8");
      for (const name of BANNED) {
        if (new RegExp(`\\b${name}\\s*\\(|\\.${name}\\b|["'\`]${name}["'\`]`).test(src)) hits.push(`${f}: ${name}`);
      }
    }
    assert.deepEqual(hits, []);
  });

  // The one request that isn't a lookup: asking the account's own phone to
  // re-upload expired media (README rule 11). It goes to no one else, and only
  // through the ingestor's seam, which reupload.ts calls on the shared pace.
  it("asks the phone for a media re-upload in one place only", async () => {
    const root = join(import.meta.dirname, "..", "src");
    const hits: string[] = [];
    for (const f of files(root)) {
      const n = (readFileSync(f, "utf8").match(/\bupdateMediaMessage\b/g) ?? []).length;
      if (n > 0) hits.push(`${f.slice(root.length + 1)}: ${n}`);
    }
    // The type on SocketLike, the guard, and the call, all in reuploadRequest().
    assert.deepEqual(hits, ["ingest/ingestor.ts: 3"]);
  });
});
