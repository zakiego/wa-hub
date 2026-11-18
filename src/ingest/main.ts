/**
 * The wa-ingest container: one read-only Baileys socket on the Vorneo number,
 * writing into the Lumbung database and uploading media to the Lumbung bucket.
 *
 * Env, all optional:
 *   LUMBUNG_URL       the engine's base URL. Unset: a local file (DATA_DIR/inbox.db)
 *                     and local media (DATA_DIR/media-store), for dev.
 *   LUMBUNG_DATABASE  default vorneo-wa, always its main branch
 *   LUMBUNG_BUCKET    default vorneo-wa
 *   LUMBUNG_TOKEN     else the Docker secret /run/secrets/lumbung-token
 *   DATA_DIR          default /data; holds wa-auth/ (the pairing) either way
 *   WA_PAIR_NUMBER    digits, only needed to pair
 *   WA_BACKFILL       "off" stops asking the phone for older history (backfill.ts)
 *   WA_AVATARS        "off" stops looking up profile photos (avatars.ts)
 *   WA_REUPLOAD       "off" stops asking the phone to re-upload expired media (reupload.ts)
 *   LOG_LEVEL         Baileys' level, default warn
 */
import { rm } from "node:fs/promises";
import { join } from "node:path";
import { ACCOUNT_ID, dbConfigFromEnv, openDb } from "../shared/db.ts";
import { objectStoreFromEnv } from "../shared/objects.ts";
import { Avatars } from "./avatars.ts";
import { Backfill } from "./backfill.ts";
import { Pacer } from "./pace.ts";
import { HEARTBEAT_MS, Ingestor, type SocketLike } from "./ingestor.ts";
import { MediaQueue } from "./media.ts";
import { MediaReupload } from "./reupload.ts";
import { Store } from "./store.ts";

const dataDir = process.env.DATA_DIR ?? "/data";
const authDir = join(dataDir, "wa-auth");
const db = await openDb(dbConfigFromEnv(process.env));
const store = new Store(db);
const objects = objectStoreFromEnv(process.env);
console.log(`[ingest] database: ${db.label}; media: ${objects.label}`);

const LEVELS = ["trace", "debug", "info", "warn", "error"];
const minLevel = Math.max(0, LEVELS.indexOf(process.env.LOG_LEVEL ?? "warn"));

/** The ILogger Baileys wants, printing warn and above as one line each. */
function logger(bindings: Record<string, unknown> = {}): Record<string, unknown> {
  const at = (level: string) => (obj: unknown, msg?: string) => {
    if (LEVELS.indexOf(level) < minLevel) return;
    const detail = typeof obj === "string" ? obj : JSON.stringify(obj, (_k, v) => (v instanceof Uint8Array ? `<${v.length} bytes>` : v));
    console.log(`[baileys:${level}] ${msg ?? ""} ${detail}`.slice(0, 2000), Object.keys(bindings).length ? bindings : "");
  };
  return {
    level: LEVELS[minLevel],
    child: (b: Record<string, unknown>) => logger({ ...bindings, ...b }),
    trace: at("trace"),
    debug: at("debug"),
    info: at("info"),
    warn: at("warn"),
    error: at("error"),
  };
}

async function makeSocket(): Promise<SocketLike> {
  const baileys = await import("baileys");
  const { state, saveCreds } = await baileys.useMultiFileAuthState(authDir);
  const { version } = await baileys.fetchLatestBaileysVersion();
  const sock = baileys.makeWASocket({
    version,
    auth: state,
    logger: logger() as never,
    // macOS("Desktop") would ask for the fullest history, but since 2026-11 WhatsApp
    // closes an unpaired "Desktop" registration with 428 before any QR or pairing
    // code. "Chrome" registers, and syncFullHistory still asks for full history.
    browser: baileys.Browsers.macOS("Chrome"),
    syncFullHistory: true,
    shouldSyncHistoryMessage: () => true,
    // Keeps the phone the "online" device, so notifications stay there.
    markOnlineOnConnect: false,
    // Retries of messages we sent: we send none.
    getMessage: async () => undefined,
  });
  sock.ev.on("creds.update", saveCreds);
  return sock as unknown as SocketLike;
}

async function download(message: unknown): Promise<Uint8Array> {
  const baileys = await import("baileys");
  // No re-upload context: Baileys would ask the phone at once, unpaced. An expired
  // link goes to reupload.ts instead, which asks on the account's pace.
  return (await baileys.downloadMediaMessage(message as never, "buffer", {})) as Buffer;
}

const reuploadOn = process.env.WA_REUPLOAD !== "off";
const media = new MediaQueue({ db, objects, download, account: ACCOUNT_ID, reupload: reuploadOn });
// Reads `ingestor` lazily, on each step, once the socket is up.
// The account's one pace (pace.ts), shared by every background request loop.
const pacer = new Pacer();
const backfill =
  process.env.WA_BACKFILL === "off" ? null : new Backfill({ store, pacer, request: () => ingestor.historyRequest() });
// Photos share the backfill's pace and take the slots it leaves idle.
const avatars =
  process.env.WA_AVATARS === "off"
    ? null
    : new Avatars({ store, objects, account: ACCOUNT_ID, pacer, backfill, request: () => ingestor.pictureRequest() });
// Expired history media, re-uploaded by the phone on the same pace.
const reupload = reuploadOn
  ? new MediaReupload({ db, pacer, request: () => ingestor.reuploadRequest(), onQueued: () => media.wake() })
  : null;
const ingestor: Ingestor = new Ingestor({
  store,
  media,
  backfill,
  makeSocket,
  clearAuth: () => rm(authDir, { recursive: true, force: true }),
  pairNumber: process.env.WA_PAIR_NUMBER?.replace(/\D/g, "") || null,
});

void media.run();
void backfill?.run();
void avatars?.run();
void reupload?.run();
await ingestor.connect();
// The first beat comes after HEARTBEAT_MS, never at start: a crash loop must not
// look alive, and must not write on every start.
const beat = setInterval(() => void ingestor.heartbeat(), HEARTBEAT_MS);

async function shutdown(signal: string) {
  console.log(`[ingest] ${signal}: closing`);
  clearInterval(beat);
  media.stop();
  backfill?.stop();
  avatars?.stop();
  reupload?.stop();
  ingestor.stop();
  // Let the event being applied finish its transaction, but not past the stop
  // grace period.
  await Promise.race([store.idle(), new Promise((r) => setTimeout(r, 10_000))]);
  db.close();
  process.exit(0);
}
process.on("SIGTERM", () => void shutdown("SIGTERM"));
process.on("SIGINT", () => void shutdown("SIGINT"));
