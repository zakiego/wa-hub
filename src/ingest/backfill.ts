/**
 * Pulls each chat's older history from the phone, the way WhatsApp Web does when
 * you scroll up. Linked as a "Chrome" device (main.ts), the pairing sync brings
 * only the last message of each chat, so this asks the phone for the 50 messages
 * before the oldest one stored, chat by chat, until a request brings nothing older.
 *
 * The one thing this process sends: a history request (a peer data operation) to
 * the account's own phone. It never reaches a customer, and no message, receipt or
 * presence goes out. Answers arrive as `messaging-history.set` with syncType
 * ON_DEMAND, which the store applies like any history chunk; the ingestor then
 * calls `answered()`.
 *
 * Paced like a person, not a script (pace.ts): one request in flight, a random
 * gap between requests, breaks, hourly and daily caps, nothing at night, and slow
 * retries for a chat the phone didn't answer. A full backfill takes days, on purpose.
 */
import { Pacer } from "./pace.ts";
import type { Store } from "./store.ts";

/** Baileys' `fetchMessageHistory`. */
export type HistoryRequest = (
  count: number,
  key: { remoteJid: string; fromMe: boolean; id: string },
  oldestMsgTimestampMs: number,
) => Promise<unknown>;

/** proto.HistorySync.HistorySyncType.ON_DEMAND */
export const ON_DEMAND = 6;
export const PAGE_SIZE = 50;
export const ANSWER_MS = 60_000;
export const RETRY_MS = 30 * 60_000;
export const MAX_MISSES = 3;
export const IDLE_MS = 5 * 60_000;

export type StepResult = "offline" | "idle" | "older" | "done" | "missed" | "failed";

export class Backfill {
  /**
   * True from the pace check before a step until its answer is recorded. The step
   * reads the database before it calls `pacer.sent()`, so another loop sharing the
   * pacer checks this too, or both could see the pace free and send together.
   */
  stepping = false;
  private stopped = false;
  private waiter: ((answered: boolean) => void) | null = null;
  private wakeUp: (() => void) | null = null;
  private readonly o: {
    store: Store;
    request: () => HistoryRequest | null;
    log: (msg: string) => void;
    now: () => number;
    pageSize: number;
    pacer: Pacer;
    answerMs: number;
    retryMs: number;
    maxMisses: number;
    idleMs: number;
  };

  constructor(opts: {
    store: Store;
    /** The open socket's requester, or null while it's down. */
    request: () => HistoryRequest | null;
    log?: (msg: string) => void;
    now?: () => number;
    pageSize?: number;
    /** Shared with every other background request loop: the account's one pace. */
    pacer?: Pacer;
    answerMs?: number;
    retryMs?: number;
    maxMisses?: number;
    idleMs?: number;
  }) {
    this.o = {
      log: (m) => console.log(m),
      now: () => Date.now(),
      pageSize: PAGE_SIZE,
      pacer: new Pacer(),
      answerMs: ANSWER_MS,
      retryMs: RETRY_MS,
      maxMisses: MAX_MISSES,
      idleMs: IDLE_MS,
      ...opts,
    };
  }

  /** Called by the ingestor once an ON_DEMAND history chunk has been stored. */
  answered() {
    const w = this.waiter;
    this.waiter = null;
    w?.(true);
  }

  /** Called when the socket opens, so a waiting loop starts at once. */
  wake() {
    this.wakeUp?.();
  }

  stop() {
    this.stopped = true;
    this.waiter?.(false);
    this.wake();
  }

  /** One request for one chat, and its outcome recorded. */
  async step(): Promise<StepResult> {
    const request = this.o.request();
    if (!request) return "offline";
    const target = await this.o.store.nextBackfill(this.o.now());
    if (!target) return "idle";

    const answer = new Promise<boolean>((resolve) => {
      const timer = setTimeout(() => {
        if (this.waiter === done) this.waiter = null;
        resolve(false);
      }, this.o.answerMs);
      const done = (ok: boolean) => {
        clearTimeout(timer);
        resolve(ok);
      };
      this.waiter = done;
    });

    this.o.pacer.sent(this.o.now());
    try {
      await request(
        this.o.pageSize,
        { remoteJid: target.jid, fromMe: target.oldest.fromMe, id: target.oldest.waMessageId },
        target.oldest.sentAt,
      );
    } catch (err) {
      this.waiter?.(false);
      this.o.log(`[backfill] request for chat ${target.chatId} failed: ${(err as Error).message}`);
      await this.o.store.markBackfill(target.chatId, {
        older: false,
        answered: false,
        now: this.o.now(),
        retryAt: this.o.now() + this.o.retryMs,
        maxMisses: this.o.maxMisses,
      });
      return "failed";
    }

    const ok = await answer;
    const after = await this.o.store.oldestMessage(target.chatId);
    const older = !!after && after.sentAt < target.oldest.sentAt;
    const now = this.o.now();
    await this.o.store.markBackfill(target.chatId, {
      older,
      answered: ok,
      now,
      retryAt: now + this.o.retryMs,
      maxMisses: this.o.maxMisses,
    });
    const result = older ? "older" : ok ? "done" : "missed";
    this.o.log(`[backfill] chat ${target.chatId}: ${result}`);
    return result;
  }

  /**
   * Runs until stop(). Before each request it asks the pacer how long to wait, so
   * waking up (the socket opening) never skips the pace: the loop just asks again.
   */
  async run() {
    while (!this.stopped) {
      let wait = this.o.request() ? this.o.pacer.wait(this.o.now()) : this.o.idleMs;
      if (wait === 0) {
        let result: StepResult;
        this.stepping = true;
        try {
          result = await this.step();
        } catch (err) {
          this.o.log(`[backfill] step failed: ${(err as Error).message}`);
          result = "failed";
        } finally {
          this.stepping = false;
        }
        // A request that went out set the pacer's next gap; asking again reads it.
        wait = result === "offline" || result === "idle" ? this.o.idleMs : this.o.pacer.wait(this.o.now());
      }
      if (wait <= 0) continue;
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
