/**
 * Media bytes to the object store (Lumbung's bucket), one at a time. WhatsApp's
 * CDN links expire, so live media (priority 0) is fetched as soon as it lands;
 * history media (priority 1) drips in behind it with a pause between items.
 *
 * A link the CDN no longer serves (403, 404 or 410: it expired) is not retried.
 * With re-upload on, the item waits as `expired` until reupload.ts asks the
 * account's own phone for a fresh copy and puts it back in this queue. With it
 * off, or once the phone has been asked MAX_REUPLOADS times, it becomes a
 * placeholder.
 */
import { createHash } from "node:crypto";
import { fromJson } from "../shared/bufferJson.ts";
import type { Db } from "../shared/db.ts";
import { mediaKey, type ObjectStore } from "../shared/objects.ts";

export type Downloader = (message: unknown) => Promise<Uint8Array>;

export const MAX_ATTEMPTS = 6;
/** The CDN's answers for a link that has expired. Retrying the same link can't help. */
export const EXPIRED_STATUSES: ReadonlySet<number> = new Set([403, 404, 410]);
/** How many times one item may be sent to the phone for a re-upload. */
export const MAX_REUPLOADS = 3;
export const HISTORY_PAUSE_MS = 1_500;
export const IDLE_POLL_MS = 30_000;

type Row = {
  id: number;
  kind: string;
  mime: string | null;
  bytes: number | null;
  priority: number;
  attempts: number;
  reupload_tries: number;
  source: string | null;
  sent_at: number;
};

export class MediaQueue {
  private wakeUp: (() => void) | null = null;
  private stopped = false;
  private readonly db: Db;
  private readonly objects: ObjectStore | null;
  private readonly download: Downloader;
  private readonly account: string;
  private readonly maxBytes: number;
  private readonly reupload: boolean;
  private readonly log: (msg: string) => void;

  constructor(opts: {
    db: Db;
    objects: ObjectStore | null;
    download: Downloader;
    account: string;
    maxBytes?: number;
    /** Whether an expired link waits for reupload.ts (true) or becomes a placeholder. */
    reupload?: boolean;
    log?: (msg: string) => void;
  }) {
    this.db = opts.db;
    this.objects = opts.objects;
    this.download = opts.download;
    this.account = opts.account;
    this.maxBytes = opts.maxBytes ?? 64 * 1024 * 1024;
    this.reupload = opts.reupload ?? false;
    this.log = opts.log ?? ((m) => console.log(m));
  }

  wake() {
    this.wakeUp?.();
  }

  stop() {
    this.stopped = true;
    this.wake();
  }

  private next(now: number): Promise<Row | undefined> {
    return this.db.get<Row>(
      `SELECT md.id, md.kind, md.mime, md.bytes, md.priority, md.attempts, md.reupload_tries, md.source, m.sent_at
       FROM media md JOIN messages m ON m.id = md.message_id
       WHERE md.status = 'pending' AND md.next_attempt_at <= ?
       ORDER BY md.priority, md.id LIMIT 1`,
      [now],
    );
  }

  /** Processes one item. Returns its priority, or null when nothing was due. */
  async runOnce(now = Date.now()): Promise<number | null> {
    const row = await this.next(now);
    if (!row) return null;
    if (!this.objects) {
      await this.fail(row, "the object store is not configured", now, true);
      return row.priority;
    }
    if (!row.source) {
      await this.placeholder(row.id, "no source message kept");
      return row.priority;
    }
    if (row.bytes != null && row.bytes > this.maxBytes) {
      await this.placeholder(row.id, `too big to fetch (${row.bytes} bytes)`);
      return row.priority;
    }
    try {
      const bytes = await this.download(fromJson(row.source));
      if (bytes.byteLength > this.maxBytes) {
        await this.placeholder(row.id, `too big to keep (${bytes.byteLength} bytes)`);
        return row.priority;
      }
      const sha = createHash("sha256").update(bytes).digest("hex");
      const key = mediaKey(this.account, row.sent_at, sha);
      await this.objects.put(key, bytes, row.mime ?? "application/octet-stream");
      await this.db.run(
        `UPDATE media SET status = 'stored', object_key = ?, sha256 = ?, bytes = ?, fetched_at = ?, error = NULL,
           attempts = attempts + 1, source = NULL WHERE id = ?`,
        [key, sha, bytes.byteLength, now, row.id],
      );
    } catch (err) {
      const status = httpStatusOf(err);
      if (status != null && EXPIRED_STATUSES.has(status)) await this.expired(row, status);
      else await this.fail(row, String((err as Error)?.message ?? err), now, false);
    }
    return row.priority;
  }

  /** An expired link: to the phone for a fresh copy, or a placeholder when that's off or used up. */
  private async expired(row: Row, status: number) {
    if (!this.reupload || row.reupload_tries >= MAX_REUPLOADS) {
      const asked = row.reupload_tries > 0 ? `, the phone asked ${row.reupload_tries}x` : "";
      await this.placeholder(row.id, `gone from the WhatsApp CDN (${status}${asked})`);
      return;
    }
    await this.db.run("UPDATE media SET status = 'expired', error = ?, attempts = attempts + 1 WHERE id = ?", [
      `link expired (${status}); waiting for the phone to re-upload`,
      row.id,
    ]);
  }

  private async placeholder(id: number, why: string) {
    await this.db.run("UPDATE media SET status = 'placeholder', error = ?, source = NULL, attempts = attempts + 1 WHERE id = ?", [why, id]);
  }

  private async fail(row: Row, why: string, now: number, keepTrying: boolean) {
    const attempts = row.attempts + 1;
    const final = !keepTrying && attempts >= MAX_ATTEMPTS;
    const delay = Math.min(6 * 3_600_000, 60_000 * 2 ** attempts);
    await this.db.run("UPDATE media SET status = ?, attempts = ?, next_attempt_at = ?, error = ? WHERE id = ?", [
      final ? "failed" : "pending",
      attempts,
      now + delay,
      why.slice(0, 500),
      row.id,
    ]);
    if (final) this.log(`[media] ${row.id} failed for good: ${why}`);
  }

  /** Runs until stop(). One download at a time, live first. */
  async run() {
    while (!this.stopped) {
      let priority: number | null = null;
      try {
        priority = await this.runOnce();
      } catch (err) {
        this.log(`[media] queue error: ${(err as Error).message}`);
      }
      if (priority === 0) continue;
      await new Promise<void>((resolve) => {
        const t = setTimeout(resolve, priority === 1 ? HISTORY_PAUSE_MS : IDLE_POLL_MS);
        this.wakeUp = () => {
          clearTimeout(t);
          resolve();
        };
      });
      this.wakeUp = null;
    }
  }
}

/** The HTTP status on a download error: Baileys' Boom keeps it in `output.statusCode`, a plain error in `status`. */
export function httpStatusOf(err: unknown): number | null {
  const e = err as { status?: unknown; output?: { statusCode?: unknown } } | null;
  const status = typeof e?.status === "number" ? e.status : e?.output?.statusCode;
  return typeof status === "number" && Number.isFinite(status) ? status : null;
}
