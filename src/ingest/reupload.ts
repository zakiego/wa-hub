/**
 * Fresh copies of history media whose CDN link has expired. WhatsApp keeps a
 * photo, voice note or document on its CDN for a few weeks; after that the link
 * answers 403/404/410 and media.ts parks the item as `expired`. This loop asks
 * the account's own phone to upload each one again, the way WhatsApp Web does
 * when you tap an old photo: Baileys' media-retry request (ingestor.ts reuploadRequest)
 * to the phone, which uploads the file and answers with a new link. No message,
 * receipt or presence goes to anyone, and nobody is notified.
 *
 * Nothing to do by hand. It works while the phone is online and still has the
 * file; a file deleted from the phone comes back as "not found" and becomes a
 * placeholder.
 *
 * Paced with the backfill and the profile photos (pace.ts, one pace for the
 * account): a random gap between requests, 40 an hour and 400 a day at most,
 * none from 23:00 to 06:00 WITA. Newest first, since a recent file is the most
 * likely still to be on the phone. Each item is asked at most MAX_REUPLOADS times.
 */
import { fromJson, toJson } from "../shared/bufferJson.ts";
import type { Db } from "../shared/db.ts";
import { MAX_REUPLOADS } from "./media.ts";
import { HOUR, MINUTE, type Pacer } from "./pace.ts";

/** The phone's re-upload, through the ingestor's seam: resolves with the message carrying its new link. */
export type ReuploadRequest = (message: unknown) => Promise<unknown>;

/** How often it looks again while offline or with nothing due. */
export const IDLE_MS = 10 * MINUTE;
/** A request the phone didn't answer (offline, a timeout) is asked again this much later. */
export const RETRY_MS = 6 * HOUR;
/** After WhatsApp says rate-overlimit (429), no requests for this long. */
export const LIMITED_MS = 6 * HOUR;
/** How long to wait for the phone's answer before counting the request as unanswered. */
export const ANSWER_TIMEOUT_MS = 60_000;

export type ReuploadStep = "offline" | "limited" | "idle" | "paced" | "queued" | "gone" | "unanswered";

type Target = { id: number; source: string; reupload_tries: number };

export class MediaReupload {
  private stopped = false;
  private wakeUp: (() => void) | null = null;
  private pausedUntil = 0;
  private readonly o: {
    db: Db;
    pacer: Pick<Pacer, "wait" | "sent">;
    request: () => ReuploadRequest | null;
    /** Tells media.ts a fresh link is waiting. */
    onQueued: () => void;
    log: (msg: string) => void;
    now: () => number;
    timeoutMs: number;
  };

  constructor(opts: {
    db: Db;
    /** The account's one pace, shared with the backfill and the profile photos. */
    pacer: Pick<Pacer, "wait" | "sent">;
    /** The open socket's re-upload request, or null while it's down. */
    request: () => ReuploadRequest | null;
    onQueued?: () => void;
    log?: (msg: string) => void;
    now?: () => number;
    timeoutMs?: number;
  }) {
    this.o = {
      onQueued: () => {},
      log: (m) => console.log(m),
      now: () => Date.now(),
      timeoutMs: ANSWER_TIMEOUT_MS,
      ...opts,
    };
  }

  stop() {
    this.stopped = true;
    this.wakeUp?.();
  }

  private next(now: number): Promise<Target | undefined> {
    return this.o.db.get<Target>(
      `SELECT md.id, md.source, md.reupload_tries FROM media md JOIN messages m ON m.id = md.message_id
       WHERE md.status = 'expired' AND md.reupload_next_at <= ? AND md.source IS NOT NULL
       ORDER BY m.sent_at DESC, md.id DESC LIMIT 1`,
      [now],
    );
  }

  /** One request for one item, or the reason there was none. `wait` is how long to sleep after. */
  async step(): Promise<{ result: ReuploadStep; wait: number }> {
    const { db, pacer } = this.o;
    if (!this.o.request()) return { result: "offline", wait: IDLE_MS };
    const start = this.o.now();
    if (this.pausedUntil > start) return { result: "limited", wait: this.pausedUntil - start };
    const target = await this.next(start);
    if (!target) return { result: "idle", wait: IDLE_MS };

    // From here to `sent()` nothing awaits, so no other loop can take the same slot.
    const now = this.o.now();
    const request = this.o.request();
    if (!request) return { result: "offline", wait: IDLE_MS };
    const paced = pacer.wait(now);
    if (paced > 0) return { result: "paced", wait: paced };
    pacer.sent(now);

    const tries = target.reupload_tries + 1;
    let result: ReuploadStep;
    try {
      const updated = await withTimeout(request(fromJson(target.source)), this.o.timeoutMs);
      await db.run(
        `UPDATE media SET status = 'pending', source = ?, attempts = 0, next_attempt_at = 0, error = NULL,
           reupload_tries = ? WHERE id = ?`,
        [toJson(updated), tries, target.id],
      );
      this.o.onQueued();
      result = "queued";
    } catch (err) {
      const status = statusOf(err);
      if (status === 429) {
        this.pausedUntil = now + LIMITED_MS;
        this.o.log(`[reupload] WhatsApp says rate-overlimit; no requests for ${LIMITED_MS / HOUR} h`);
        await db.run("UPDATE media SET reupload_next_at = ? WHERE id = ?", [now + LIMITED_MS, target.id]);
        result = "limited";
      } else if (refused(err, status) || tries >= MAX_REUPLOADS) {
        const why = refused(err, status) ? "the phone no longer has it" : `the phone didn't answer ${tries}x`;
        await db.run(
          "UPDATE media SET status = 'placeholder', source = NULL, error = ?, reupload_tries = ? WHERE id = ?",
          [`${why}: ${messageOf(err)}`.slice(0, 500), tries, target.id],
        );
        result = "gone";
      } else {
        await db.run("UPDATE media SET reupload_tries = ?, reupload_next_at = ?, error = ? WHERE id = ?", [
          tries,
          now + RETRY_MS,
          `re-upload not answered: ${messageOf(err)}`.slice(0, 500),
          target.id,
        ]);
        result = "unanswered";
      }
      this.o.log(`[reupload] media ${target.id}: ${result} (${messageOf(err)})`);
    }
    return { result, wait: Math.max(pacer.wait(this.o.now()), this.pausedUntil - this.o.now(), 0) };
  }

  /** Runs until stop(): a step, the wait it asked for, the next. */
  async run() {
    while (!this.stopped) {
      let wait: number;
      try {
        ({ wait } = await this.step());
      } catch (err) {
        this.o.log(`[reupload] step failed: ${(err as Error).message}`);
        wait = IDLE_MS;
      }
      if (wait <= 0 || this.stopped) continue;
      await new Promise<void>((resolve) => {
        const t = setTimeout(resolve, wait);
        this.wakeUp = () => {
          clearTimeout(t);
          resolve();
        };
      });
      this.wakeUp = null;
    }
  }
}

function messageOf(err: unknown): string {
  return String((err as Error)?.message ?? err);
}

function statusOf(err: unknown): number | null {
  const e = err as { data?: unknown; output?: { statusCode?: unknown } } | null;
  if (typeof e?.data === "number") return e.data;
  const s = e?.output?.statusCode;
  return typeof s === "number" && s !== 500 ? s : null;
}

/**
 * The phone's "I don't have it": Baileys throws "Media re-upload failed by
 * device (NOT_FOUND)" with status 404, or (DECRYPTION_ERROR) with 412.
 */
function refused(err: unknown, status: number | null): boolean {
  return /failed by device/i.test(messageOf(err)) || status === 404 || status === 410 || status === 412;
}

function withTimeout<T>(p: Promise<T>, ms: number): Promise<T> {
  let t: ReturnType<typeof setTimeout>;
  return Promise.race([
    p.finally(() => clearTimeout(t)),
    new Promise<never>((_, reject) => {
      t = setTimeout(() => reject(new Error(`no answer from the phone in ${ms / 1000} s`)), ms);
    }),
  ]);
}
