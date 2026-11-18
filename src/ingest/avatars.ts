/**
 * Profile photos for the inbox's avatars. For each chat (people and groups), it asks
 * WhatsApp's server for the photo's URL, the way WhatsApp Web does when a chat row
 * scrolls into view, downloads the bytes at once (the URL expires), and stores them
 * in the bucket under avatars/. Each chat is asked again about weekly.
 *
 * The lookup is a read-only query (an `iq get` on `w:profile:picture`) to WhatsApp's
 * server: no message, receipt or presence, and nobody is notified. It asks for the
 * "preview" size (96 px), which is what WhatsApp Web loads for the chat list; the
 * inbox draws avatars at 36 and 44 px, so the full 640 px photo would add bytes and
 * nothing a person sees.
 *
 * Paced with the history backfill (pace.ts, one pace for the account). The backfill
 * goes first: while it has a chat due or a request out, photos wait. But most of its
 * pending chats are waiting out a 30-minute retry, so most pace slots go unused, and
 * photos take those. The two never send together, and the account's caps (40 an
 * hour, 400 a day) hold for both combined.
 *
 * A hidden photo (privacy "My contacts", 401) or none at all (404, or no URL) is
 * recorded as no photo, so it isn't asked again until the next refresh.
 */
import { createHash } from "node:crypto";
import { avatarKey, type ObjectStore } from "../shared/objects.ts";
import { HOUR, MINUTE, type Pacer } from "./pace.ts";
import type { Store } from "./store.ts";

/** Baileys' `profilePictureUrl(jid, "preview")`: the photo's CDN URL, or undefined for none. */
export type PictureRequest = (jid: string) => Promise<string | undefined>;
export type PictureFetch = (url: string) => Promise<{ bytes: Uint8Array; type: string }>;

const DAY = 24 * HOUR;
/** Each chat is asked again 6 to 8 days after its last answer, spread so refreshes don't bunch. */
export const REFRESH_MIN_MS = 6 * DAY;
export const REFRESH_MAX_MS = 8 * DAY;
/** A lookup without an answer (a timeout, a CDN error) is tried again this much later. */
export const RETRY_MS = 12 * HOUR;
/** How often it looks again while offline, behind the backfill, or with nothing due. */
export const IDLE_MS = 10 * MINUTE;
/**
 * After stepping aside for a backfill chat that's due, look again this much later. By
 * then the backfill has sent (and the pace says how long to wait) or found nothing to
 * send (and the slot is free).
 */
export const YIELD_MS = 15_000;
/** After WhatsApp says rate-overlimit (429), no lookups for this long. */
export const LIMITED_MS = 6 * HOUR;
export const MAX_BYTES = 1024 * 1024;
const FETCH_TIMEOUT_MS = 30_000;
/** What WhatsApp Web sends for CDN downloads, and what Baileys' media download sends too. */
const ORIGIN = "https://web.whatsapp.com";

/** WhatsApp's "no photo for you" answers: 401 not-authorized (privacy), 403, 404 item-not-found. */
const NO_PHOTO = new Set([401, 403, 404]);

/** What photos need from the backfill to let it go first. */
export type BackfillTurn = {
  /** True while a backfill step is in flight. */
  stepping: boolean;
  /** Starts the backfill's next step now instead of after its idle sleep. */
  wake?: () => void;
};

export type AvatarStep = "offline" | "backfill" | "limited" | "idle" | "paced" | "stored" | "none" | "failed";

export class Avatars {
  private stopped = false;
  private wakeUp: (() => void) | null = null;
  private pausedUntil = 0;
  private readonly o: {
    store: Store;
    objects: ObjectStore;
    account: string;
    pacer: Pick<Pacer, "wait" | "sent">;
    request: () => PictureRequest | null;
    fetchPicture: PictureFetch;
    backfill: BackfillTurn | null;
    log: (msg: string) => void;
    now: () => number;
    random: () => number;
  };

  constructor(opts: {
    store: Store;
    objects: ObjectStore;
    account: string;
    /** The account's one pace, shared with the history backfill. */
    pacer: Pick<Pacer, "wait" | "sent">;
    /** The open socket's lookup, or null while it's down. */
    request: () => PictureRequest | null;
    fetchPicture?: PictureFetch;
    /** The running backfill, or null when it's off. While it has a chat due or a request out, photos wait. */
    backfill?: BackfillTurn | null;
    log?: (msg: string) => void;
    now?: () => number;
    random?: () => number;
  }) {
    this.o = {
      fetchPicture: (url) => fetchPicture(url),
      backfill: null,
      log: (m) => console.log(m),
      now: () => Date.now(),
      random: Math.random,
      ...opts,
    };
  }

  stop() {
    this.stopped = true;
    this.wakeUp?.();
  }

  /** One lookup for one chat, or the reason there was none. `wait` is how long to sleep after. */
  async step(): Promise<{ result: AvatarStep; wait: number }> {
    const { store, pacer } = this.o;
    if (!this.o.request()) return { result: "offline", wait: IDLE_MS };
    const start = this.o.now();
    if (this.pausedUntil > start) return { result: "limited", wait: this.pausedUntil - start };
    // Cheap checks first: while the pace is busy there's nothing to decide.
    const busy = pacer.wait(start);
    if (busy > 0) return { result: "paced", wait: busy };
    const backfill = this.o.backfill;
    if (backfill?.stepping) return { result: "backfill", wait: YIELD_MS };
    if (backfill && (await store.backfillDue(start)) > 0) {
      // The backfill may be in its idle sleep; wake it so the slot isn't wasted.
      backfill.wake?.();
      return { result: "backfill", wait: YIELD_MS };
    }
    const target = await store.nextAvatar(start);
    if (!target) return { result: "idle", wait: IDLE_MS };

    // From here to `sent()` nothing awaits, so no other loop can take the same slot.
    const now = this.o.now();
    const request = this.o.request();
    if (!request) return { result: "offline", wait: IDLE_MS };
    if (this.o.backfill?.stepping) return { result: "backfill", wait: YIELD_MS };
    const paced = pacer.wait(now);
    if (paced > 0) return { result: "paced", wait: paced };
    pacer.sent(now);

    const result = await this.lookup(request, target.chatId, target.jid, now);
    if (result !== "stored") this.o.log(`[avatars] chat ${target.chatId}: ${result}`);
    return { result, wait: Math.max(pacer.wait(this.o.now()), this.pausedUntil - this.o.now(), 0) };
  }

  private async lookup(request: PictureRequest, chatId: number, jid: string, now: number): Promise<AvatarStep> {
    const { store } = this.o;
    const refreshAt = now + REFRESH_MIN_MS + Math.floor(this.o.random() * (REFRESH_MAX_MS - REFRESH_MIN_MS));
    let url: string | undefined;
    try {
      url = await request(jid);
    } catch (err) {
      const code = codeOf(err);
      if (code != null && NO_PHOTO.has(code)) {
        await store.setAvatar(chatId, null, now, refreshAt);
        return "none";
      }
      if (code === 429) {
        this.pausedUntil = now + LIMITED_MS;
        this.o.log(`[avatars] WhatsApp says rate-overlimit; no lookups for ${LIMITED_MS / HOUR} h`);
        await store.retryAvatar(chatId, now + LIMITED_MS);
        return "limited";
      }
      this.o.log(`[avatars] lookup for chat ${chatId} failed: ${(err as Error)?.message ?? err}`);
      await store.retryAvatar(chatId, now + RETRY_MS);
      return "failed";
    }
    if (!url) {
      await store.setAvatar(chatId, null, now, refreshAt);
      return "none";
    }
    try {
      const pic = await this.o.fetchPicture(url);
      const sha = createHash("sha256").update(pic.bytes).digest("hex");
      const key = avatarKey(this.o.account, sha);
      await this.o.objects.put(key, pic.bytes, pic.type);
      await store.setAvatar(chatId, key, this.o.now(), refreshAt);
      return "stored";
    } catch (err) {
      this.o.log(`[avatars] download for chat ${chatId} failed: ${(err as Error)?.message ?? err}`);
      await store.retryAvatar(chatId, now + RETRY_MS);
      return "failed";
    }
  }

  /** Runs until stop(): a step, the wait it asked for, the next. */
  async run() {
    while (!this.stopped) {
      let wait: number;
      try {
        ({ wait } = await this.step());
      } catch (err) {
        this.o.log(`[avatars] step failed: ${(err as Error).message}`);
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

/** The error code WhatsApp answered with: Baileys puts an `<error code>` in `data`. */
export function codeOf(err: unknown): number | null {
  const e = err as { data?: unknown; output?: { statusCode?: number } } | null;
  if (typeof e?.data === "number" && Number.isFinite(e.data)) return e.data;
  const status = e?.output?.statusCode;
  return typeof status === "number" && status !== 500 ? status : null;
}

/**
 * Downloads a photo from WhatsApp's CDN (pps.whatsapp.net). Anything else, a
 * redirect, a non-image or more than MAX_BYTES is refused.
 */
export async function fetchPicture(url: string, fetchImpl: typeof fetch = fetch, maxBytes = MAX_BYTES) {
  const u = new URL(url);
  if (u.protocol !== "https:" || !(u.hostname === "whatsapp.net" || u.hostname.endsWith(".whatsapp.net"))) {
    throw new Error(`not a WhatsApp photo URL (${u.hostname})`);
  }
  const res = await fetchImpl(u, { headers: { origin: ORIGIN }, redirect: "error", signal: AbortSignal.timeout(FETCH_TIMEOUT_MS) });
  if (!res.ok) {
    await res.body?.cancel();
    throw new Error(`HTTP ${res.status} from the CDN`);
  }
  const type = (res.headers.get("content-type") ?? "").split(";")[0]!.trim().toLowerCase();
  if (!/^image\/(jpeg|png|webp)$/.test(type)) {
    await res.body?.cancel();
    throw new Error(`not an image (${type || "no content-type"})`);
  }
  if (Number(res.headers.get("content-length") ?? 0) > maxBytes) {
    await res.body?.cancel();
    throw new Error("photo too big");
  }
  const bytes = new Uint8Array(await res.arrayBuffer());
  if (bytes.byteLength === 0) throw new Error("empty photo");
  if (bytes.byteLength > maxBytes) throw new Error("photo too big");
  return { bytes, type };
}
