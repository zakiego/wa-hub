import assert from "node:assert/strict";
import { describe, it } from "node:test";
import { fromJson } from "../src/shared/bufferJson.ts";
import type { ObjectStore } from "../src/shared/objects.ts";
import { httpStatusOf, MAX_REUPLOADS, MediaQueue } from "../src/ingest/media.ts";
import { Pacer } from "../src/ingest/pace.ts";
import { IDLE_MS, LIMITED_MS, MediaReupload, RETRY_MS, type ReuploadRequest } from "../src/ingest/reupload.ts";
import { Store } from "../src/ingest/store.ts";
import { freshDb } from "./db.ts";
import { at, dmPn, image, upsert } from "./fixtures.ts";

/** 10:00 WITA on 17 Nov 2026, outside the pacer's quiet hours. */
const MORNING = Date.parse("2026-11-17T02:00:00Z");
const NOW = MORNING;
const JPEG = new Uint8Array([0xff, 0xd8, 0xff, 0xe0, 1, 2, 3]);

/** Baileys' error for an HTTP answer from the CDN: a Boom with `output.statusCode` and no `status`. */
const cdnError = (status: number) =>
  Object.assign(new Error(`Failed to fetch stream from https://mmg.whatsapp.net/x`), { output: { statusCode: status } });

type MediaRow = { status: string; error: string | null; source: string | null; reupload_tries: number; reupload_next_at: number; attempts: number };

async function harness(opts: { download?: (message: unknown) => Promise<Uint8Array>; reupload?: boolean } = {}) {
  const db = await freshDb();
  const store = new Store(db);
  // Two history photos, a day apart.
  await store.ingest("messages.upsert", upsert([image(dmPn(), "Lama", at("2026-09-28T02:00:00Z"))], "append"), NOW);
  await store.ingest("messages.upsert", upsert([image(dmPn(), "Lebih baru", at("2026-09-29T02:00:00Z"))], "append"), NOW);
  const puts: string[] = [];
  const objects: ObjectStore = {
    label: "fake",
    async put(key) {
      puts.push(key);
    },
    get: async () => new Response(null, { status: 404 }),
  };
  const queue = new MediaQueue({
    db,
    objects,
    account: "vorneo",
    download: opts.download ?? (async () => JPEG),
    reupload: opts.reupload ?? true,
    log: () => {},
  });
  const rows = async () =>
    (await db.all<MediaRow & { id: number }>(
      "SELECT id, status, error, source, reupload_tries, reupload_next_at, attempts FROM media ORDER BY id",
    )).map((r) => ({ ...r }));
  return { db, store, queue, puts, rows };
}

function loop(
  db: Awaited<ReturnType<typeof freshDb>>,
  opts: { answer?: ReuploadRequest; online?: boolean; clock?: { t: number }; pacer?: Pacer } = {},
) {
  const clock = opts.clock ?? { t: MORNING };
  const asked: unknown[] = [];
  let queued = 0;
  const logs: string[] = [];
  const request: ReuploadRequest = async (message) => {
    asked.push(message);
    return (opts.answer ?? (async (m) => m))(message);
  };
  const r = new MediaReupload({
    db,
    pacer: opts.pacer ?? new Pacer({ random: () => 0.5 }),
    request: () => (opts.online === false ? null : request),
    onQueued: () => queued++,
    log: (m) => logs.push(m),
    now: () => clock.t,
    timeoutMs: 50,
  });
  return { r, asked, queued: () => queued, logs, clock };
}

describe("an expired CDN link in the media queue", () => {
  it("reads the status off Baileys' Boom, which has no `status`", () => {
    assert.equal(httpStatusOf(cdnError(403)), 403);
    assert.equal(httpStatusOf(Object.assign(new Error("x"), { status: 410 })), 410);
    assert.equal(httpStatusOf(new Error("fetch failed")), null);
  });

  for (const status of [403, 404, 410]) {
    it(`waits for the phone on ${status} instead of retrying the same link`, async () => {
      const h = await harness({ download: async () => Promise.reject(cdnError(status)) });
      await h.queue.runOnce(NOW);
      const [first] = await h.rows();
      assert.equal(first!.status, "expired");
      assert.match(first!.error ?? "", new RegExp(`link expired \\(${status}\\)`));
      assert.ok(first!.source, "the message is kept so the phone can be asked");
    });
  }

  it("becomes a placeholder at once when re-upload is off", async () => {
    const h = await harness({ download: async () => Promise.reject(cdnError(403)), reupload: false });
    await h.queue.runOnce(NOW);
    const [first] = await h.rows();
    assert.equal(first!.status, "placeholder");
    assert.equal(first!.source, null);
    assert.match(first!.error ?? "", /gone from the WhatsApp CDN \(403\)/);
  });

  it("stops asking after MAX_REUPLOADS and says how often the phone was asked", async () => {
    const h = await harness({ download: async () => Promise.reject(cdnError(403)) });
    const [first] = await h.rows();
    await h.db.run("UPDATE media SET reupload_tries = ? WHERE id = ?", [MAX_REUPLOADS, first!.id]);
    await h.queue.runOnce(NOW);
    const [after] = await h.rows();
    assert.equal(after!.status, "placeholder");
    assert.match(after!.error ?? "", new RegExp(`phone asked ${MAX_REUPLOADS}x`));
  });

  it("still retries a network error with backoff", async () => {
    const h = await harness({ download: async () => Promise.reject(new Error("fetch failed")) });
    await h.queue.runOnce(NOW);
    const [first] = await h.rows();
    assert.equal(first!.status, "pending");
    assert.equal(first!.attempts, 1);
  });
});

describe("MediaReupload", () => {
  async function expiredPair() {
    const h = await harness({ download: async () => Promise.reject(cdnError(403)) });
    await h.queue.runOnce(NOW);
    await h.queue.runOnce(NOW);
    return h;
  }

  it("asks for the newest first and puts the fresh copy back in the media queue", async () => {
    const h = await expiredPair();
    const fresh = (m: unknown) => {
      const msg = m as { message: { imageMessage: { directPath: string } } };
      msg.message.imageMessage.directPath = "/v/fresh.enc";
      return Promise.resolve(msg);
    };
    const l = loop(h.db, { answer: fresh });
    const step = await l.r.step();
    assert.equal(step.result, "queued");
    assert.ok(step.wait > 0, "then it waits for the pace");
    assert.equal(l.queued(), 1);
    const caption = (l.asked[0] as { message: { imageMessage: { caption: string } } }).message.imageMessage.caption;
    assert.equal(caption, "Lebih baru");
    const rows = await h.rows();
    const newer = rows[1]!;
    assert.equal(newer.status, "pending");
    assert.equal(newer.reupload_tries, 1);
    assert.equal(newer.error, null);
    const saved = fromJson<{ message: { imageMessage: { directPath: string } } }>(newer.source!);
    assert.equal(saved.message.imageMessage.directPath, "/v/fresh.enc");
    assert.equal(rows[0]!.status, "expired", "the older one waits its turn");
  });

  it("downloads and stores the photo once the phone has re-uploaded it", async () => {
    let calls = 0;
    const h = await harness({
      download: async () => (++calls <= 2 ? Promise.reject(cdnError(403)) : JPEG),
    });
    await h.queue.runOnce(NOW);
    await h.queue.runOnce(NOW);
    await loop(h.db).r.step();
    await h.queue.runOnce(NOW);
    assert.equal((await h.rows())[1]!.status, "stored");
    assert.equal(h.puts.length, 1);
  });

  it("makes a placeholder when the phone no longer has the file", async () => {
    const h = await expiredPair();
    const gone: ReuploadRequest = async () => {
      throw Object.assign(new Error("Media re-upload failed by device (NOT_FOUND)"), { output: { statusCode: 404 } });
    };
    const l = loop(h.db, { answer: gone });
    assert.equal((await l.r.step()).result, "gone");
    const newer = (await h.rows())[1]!;
    assert.equal(newer.status, "placeholder");
    assert.equal(newer.source, null);
    assert.match(newer.error ?? "", /phone no longer has it/);
  });

  it("asks again later when the phone doesn't answer, and gives up after MAX_REUPLOADS", async () => {
    const h = await expiredPair();
    const silent: ReuploadRequest = () => new Promise(() => {});
    const clock = { t: MORNING };
    const l = loop(h.db, { answer: silent, clock, pacer: new Pacer({ random: () => 0.5, minGapMs: 0, maxGapMs: 1 }) });
    assert.equal((await l.r.step()).result, "unanswered");
    let newer = (await h.rows())[1]!;
    assert.equal(newer.status, "expired");
    assert.equal(newer.reupload_next_at, MORNING + RETRY_MS);
    assert.match(newer.error ?? "", /no answer from the phone/);
    // The older one is due now, so it's next while the newer one waits.
    assert.equal((await l.r.step()).result, "unanswered");
    for (let i = 1; i < MAX_REUPLOADS; i++) {
      clock.t += RETRY_MS + 1;
      await l.r.step();
      await l.r.step();
    }
    newer = (await h.rows())[1]!;
    assert.equal(newer.status, "placeholder");
    assert.match(newer.error ?? "", new RegExp(`didn't answer ${MAX_REUPLOADS}x`));
  });

  it("pauses everything for hours on rate-overlimit", async () => {
    const h = await expiredPair();
    const limited: ReuploadRequest = async () => {
      throw Object.assign(new Error("rate-overlimit"), { data: 429 });
    };
    const l = loop(h.db, { answer: limited });
    const first = await l.r.step();
    assert.equal(first.result, "limited");
    assert.ok(first.wait >= LIMITED_MS - 1);
    assert.equal((await l.r.step()).result, "limited");
    assert.equal(l.asked.length, 1);
  });

  it("asks nothing while offline, at night, or with nothing expired", async () => {
    const h = await expiredPair();
    assert.deepEqual(await loop(h.db, { online: false }).r.step(), { result: "offline", wait: IDLE_MS });
    // 01:00 WITA is inside the quiet hours.
    const night = loop(h.db, { clock: { t: Date.parse("2026-11-17T17:00:00Z") } });
    assert.equal((await night.r.step()).result, "paced");
    assert.equal(night.asked.length, 0);
    const empty = await harness();
    assert.equal((await loop(empty.db).r.step()).result, "idle");
  });

  it("shares one pace with the other loops", async () => {
    const h = await expiredPair();
    const pacer = new Pacer({ random: () => 0.5 });
    pacer.sent(MORNING);
    const l = loop(h.db, { pacer });
    assert.equal((await l.r.step()).result, "paced");
    assert.equal(l.asked.length, 0);
  });
});

describe("the migration", () => {
  it("gives media that failed for good, with its message kept, one more go", async () => {
    const db = await freshDb();
    const store = new Store(db);
    await store.ingest("messages.upsert", upsert([image(dmPn(), "x", at("2026-09-28T02:00:00Z"))], "append"), NOW);
    await db.run("UPDATE media SET status = 'failed', attempts = 6, error = 'Failed to fetch stream'");
    // Re-run the media re-upload migration's UPDATE (the fourth) as it shipped.
    const { MIGRATIONS } = await import("../src/shared/schema.ts");
    const last = MIGRATIONS[3]!;
    await db.run(last[last.length - 1]!);
    const row = await db.get<{ status: string; attempts: number; error: string | null }>("SELECT status, attempts, error FROM media");
    assert.deepEqual({ ...row }, { status: "pending", attempts: 0, error: null });
  });
});
