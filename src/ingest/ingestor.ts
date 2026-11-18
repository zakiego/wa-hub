/**
 * The socket's lifecycle, written against a small interface so tests drive it with
 * a fake socket. The rules it enforces (design doc, "Baileys plan"):
 *
 * 1. Read-only toward people. Nothing here sends a message, receipt or presence;
 *    test/ingestor.test.ts fails if a write call shows up anywhere in src/. The only
 *    requests out are history from the account's own phone (backfill.ts) and
 *    read-only profile photo lookups (avatars.ts), both paced by pace.ts.
 * 2. Its own pairing, apart from the old Vorneo Agent bot (removed 2026-11-17).
 * 3. A desktop fingerprint and full history on link (set by the factory in main.ts).
 * 4. Calm reconnects (backoff.ts).
 * 5. Park on 401, 403, 440 and 463: close, record why, and idle until a person
 *    re-pairs. The process never exits, so no restart policy can loop it.
 * 7. Media at once (media.ts).
 * 8. A heartbeat at most every 10 minutes, never on start.
 */
import type { PictureRequest } from "./avatars.ts";
import type { ReuploadRequest } from "./reupload.ts";
import { ON_DEMAND, type Backfill, type HistoryRequest } from "./backfill.ts";
import type { MediaQueue } from "./media.ts";
import { Backoff, PARK_CODES } from "./backoff.ts";
import type { EventKind, Store } from "./store.ts";

export type SocketLike = {
  ev: { on(event: string, fn: (arg: never) => void): void };
  user?: { id?: string; lid?: string } | null;
  authState: { creds: { registered?: boolean; account?: unknown } };
  requestPairingCode(phoneNumber: string): Promise<string>;
  /** The history request to the account's own phone (backfill.ts). */
  fetchMessageHistory?: HistoryRequest;
  /** The read-only profile photo lookup (avatars.ts). */
  profilePictureUrl?: (jid: string, type?: "preview" | "image", timeoutMs?: number) => Promise<string | undefined>;
  /** The media-retry request to the account's own phone (reupload.ts). */
  updateMediaMessage?: (message: never) => Promise<unknown>;
  end(error: Error | undefined): void;
};

export type IngestorDeps = {
  store: Store;
  media: Pick<MediaQueue, "wake">;
  backfill?: Pick<Backfill, "answered" | "wake"> | null;
  makeSocket: () => Promise<SocketLike>;
  /** Deletes a half-finished pairing so the next socket asks for a fresh code. */
  clearAuth: () => Promise<void>;
  pairNumber: string | null;
  log?: (msg: string) => void;
  now?: () => number;
  setTimer?: (fn: () => void, ms: number) => unknown;
  backoff?: Backoff;
};

export const HEARTBEAT_MS = 10 * 60_000;
export const MAX_PAIRING_ATTEMPTS = 5;
export const PICTURE_TIMEOUT_MS = 30_000;

const EVENTS: readonly EventKind[] = [
  "messages.upsert",
  "messaging-history.set",
  "messages.update",
  "contacts.upsert",
  "contacts.update",
  "chats.upsert",
  "groups.upsert",
  "groups.update",
  "lid-mapping.update",
];

export class Ingestor {
  socket: SocketLike | null = null;
  state: "idle" | "connecting" | "open" | "closed" | "parked" = "idle";
  parkedReason: string | null = null;
  private openedAt = 0;
  private pairingAttempts = 0;
  private askedForCode = false;
  private readonly d: Required<IngestorDeps>;

  constructor(deps: IngestorDeps) {
    this.d = {
      log: (m) => console.log(m),
      now: () => Date.now(),
      setTimer: (fn, ms) => setTimeout(fn, ms),
      backoff: new Backoff(),
      backfill: null,
      ...deps,
    };
  }

  async connect() {
    if (this.state === "parked") return;
    this.state = "connecting";
    this.askedForCode = false;
    const sock = await this.d.makeSocket();
    this.socket = sock;
    sock.ev.on("connection.update", ((u: Record<string, unknown>) => void this.onConnection(sock, u)) as never);
    for (const kind of EVENTS) {
      sock.ev.on(kind, ((payload: unknown) => this.onEvent(sock, kind, payload)) as never);
    }
    sock.ev.on("messaging-history.status", ((s: { status?: string }) => {
      if (sock === this.socket && s?.status === "complete") {
        this.d.store.historyComplete(this.d.now()).catch((err) => this.d.log(`[ingest] history status failed: ${(err as Error).message}`));
      }
    }) as never);
  }

  /** Not awaited by Baileys: the store queues events, so they still apply in order. */
  private onEvent(sock: SocketLike, kind: EventKind, payload: unknown) {
    if (sock !== this.socket) return;
    this.d.store.ingest(kind, payload, this.d.now()).then(
      (result) => {
        if (result.media.length) this.d.media.wake();
        // An answer to a history request, now stored: the backfill checks what came.
        if (kind === "messaging-history.set" && (payload as { syncType?: number })?.syncType === ON_DEMAND) {
          this.d.backfill?.answered();
        }
      },
      // The raw event is stored with its error; `replay` picks it up after a fix.
      (err) => this.d.log(`[ingest] ${kind} failed: ${(err as Error).message}`),
    );
  }

  private async onConnection(sock: SocketLike, u: Record<string, unknown>) {
    if (sock !== this.socket || this.state === "parked") return;
    const now = this.d.now();
    const registered = !!sock.authState.creds.registered || !!sock.authState.creds.account;

    if (u.qr && !registered) {
      if (!this.d.pairNumber) {
        await this.park("not paired: set WA_PAIR_NUMBER to the account's number and restart its ingest container");
        return;
      }
      if (!this.askedForCode) {
        this.askedForCode = true;
        try {
          const code = await sock.requestPairingCode(this.d.pairNumber);
          this.d.log(`[ingest] PAIRING CODE for ${this.d.pairNumber}: ${code}`);
          this.d.log("[ingest] On the phone: Linked devices > Link a device > Link with phone number instead");
        } catch (err) {
          this.d.log(`[ingest] pairing code request failed: ${(err as Error).message}`);
        }
      }
    }

    if (u.connection === "connecting" && this.state !== "connecting") this.state = "connecting";

    if (u.connection === "open") {
      this.state = "open";
      this.openedAt = now;
      this.pairingAttempts = 0;
      await this.record(this.d.store.setMe(sock.user?.id, sock.user?.lid));
      await this.record(this.d.store.setSocket("open", null, now));
      this.d.log(`[ingest] connected as ${sock.user?.id ?? "?"}`);
      this.d.backfill?.wake();
    }

    if (u.connection === "close") {
      const err = (u.lastDisconnect as { error?: { output?: { statusCode?: number }; message?: string } } | undefined)?.error;
      const code = err?.output?.statusCode ?? 0;
      this.d.backoff.opened(this.openedAt, now);
      this.openedAt = 0;

      if (code === 401 && !registered) {
        // The pairing never completed (code expired or nobody typed it). What's on
        // disk is a half-written attempt WhatsApp will reject again.
        this.pairingAttempts++;
        if (this.pairingAttempts > MAX_PAIRING_ATTEMPTS) {
          await this.park(`pairing failed ${MAX_PAIRING_ATTEMPTS} times; check WA_PAIR_NUMBER and restart`);
          return;
        }
        await this.d.clearAuth();
        await this.scheduleReconnect(this.d.backoff.next(now), `pairing did not complete (attempt ${this.pairingAttempts})`);
        return;
      }
      const park = PARK_CODES[code];
      if (park) {
        await this.park(park);
        return;
      }
      if (code === 515) {
        // Restart required: WhatsApp's normal request right after a pairing.
        await this.scheduleReconnect(1_000, "restart required after pairing");
        return;
      }
      await this.scheduleReconnect(this.d.backoff.next(now), `closed (${code || err?.message || "unknown"})`);
    }
  }

  /** A socket state the database couldn't record is logged, never thrown: the
   *  socket's own lifecycle must go on even while the database is unreachable. */
  private async record(write: Promise<void>) {
    try {
      await write;
    } catch (err) {
      this.d.log(`[ingest] could not record socket state: ${(err as Error).message}`);
    }
  }

  private async scheduleReconnect(ms: number, why: string) {
    this.state = "closed";
    // The timer is set before the write, so a slow database never delays a redial.
    this.d.setTimer(() => {
      this.connect().catch((err) => {
        this.d.log(`[ingest] connect failed: ${(err as Error).message}`);
        void this.scheduleReconnect(this.d.backoff.next(this.d.now()), "connect threw");
      });
    }, ms);
    this.d.log(`[ingest] ${why}; reconnecting in ${Math.round(ms / 1000)} s`);
    await this.record(this.d.store.setSocket("closed", `${why}; reconnecting in ${Math.round(ms / 1000)} s`, this.d.now()));
  }

  /** Stops talking to WhatsApp until a person acts. The process stays up and idle. */
  async park(reason: string) {
    this.state = "parked";
    this.parkedReason = reason;
    const sock = this.socket;
    this.socket = null;
    try {
      sock?.end(undefined);
    } catch {
      // already closed
    }
    this.d.log(`[ingest] PARKED: ${reason}. See wa-inbox/README.md, "Re-pair".`);
    await this.record(this.d.store.setSocket("parked", reason, this.d.now()));
  }

  /** The open socket's history request, for backfill.ts; null while it's down. */
  historyRequest(): HistoryRequest | null {
    const sock = this.socket;
    if (this.state !== "open" || !sock?.fetchMessageHistory) return null;
    return (count, key, ts) => sock.fetchMessageHistory!(count, key, ts);
  }

  /** The open socket's profile photo lookup, for avatars.ts; null while it's down. */
  pictureRequest(): PictureRequest | null {
    const sock = this.socket;
    if (this.state !== "open" || !sock?.profilePictureUrl) return null;
    return (jid) => sock.profilePictureUrl!(jid, "preview", PICTURE_TIMEOUT_MS);
  }

  /** The open socket's media re-upload request, for reupload.ts; null while it's down. */
  reuploadRequest(): ReuploadRequest | null {
    const sock = this.socket;
    if (this.state !== "open" || !sock?.updateMediaMessage) return null;
    return (message) => sock.updateMediaMessage!(message as never);
  }

  /** Throttled pulse: called every HEARTBEAT_MS by main.ts, never at start. */
  async heartbeat() {
    try {
      await this.d.store.heartbeat(this.d.now());
    } catch (err) {
      this.d.log(`[ingest] heartbeat failed: ${(err as Error).message}`);
    }
  }

  stop() {
    const sock = this.socket;
    this.socket = null;
    this.state = "closed";
    try {
      sock?.end(undefined);
    } catch {
      // already closed
    }
  }
}
