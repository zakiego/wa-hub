/**
 * The media store, one per account (ADR 0002). In production it is the account's
 * bucket in Lumbung, through its REST object API; in dev and tests, plain files
 * under DATA_DIR/<account>/media-store. Only PUT and GET: the ingest process
 * uploads media, the app serves it, and nothing lists or deletes the bucket.
 *
 * `get` answers like an HTTP origin would (200, 206, 304 or 404), so the app can
 * pass the response on without translating it.
 */
import { createHash } from "node:crypto";
import { createReadStream, existsSync } from "node:fs";
import { mkdir, readFile, stat, writeFile } from "node:fs/promises";
import { dirname, join, resolve, sep } from "node:path";
import { Readable } from "node:stream";
import type { Account } from "./accounts.ts";
import { lumbungToken } from "./db.ts";

export type GetOptions = { range?: string | null; ifNoneMatch?: string | null };

export type ObjectStore = {
  readonly label: string;
  put(key: string, body: Uint8Array | string, contentType: string): Promise<void>;
  get(key: string, opts?: GetOptions): Promise<Response>;
};

/** The account's Lumbung bucket when LUMBUNG_URL is set, local files under DATA_DIR/<account>/ otherwise. */
export function objectStoreFor(env: NodeJS.ProcessEnv, account: Account): ObjectStore {
  if (env.LUMBUNG_URL) {
    return createLumbungStore({ url: env.LUMBUNG_URL, bucket: account.bucket, token: lumbungToken(env, account.id) });
  }
  return createLocalStore(join(env.DATA_DIR ?? "/data", account.id, "media-store"));
}

export function createLumbungStore(
  cfg: { url: string; bucket: string; token: string | null },
  fetchImpl: typeof fetch = fetch,
): ObjectStore {
  const base = `${cfg.url.replace(/\/+$/, "")}/v1/buckets/${encodeURIComponent(cfg.bucket)}/object`;
  const urlOf = (key: string) => `${base}?key=${encodeURIComponent(key)}`;
  const auth = (): Record<string, string> => (cfg.token ? { authorization: `Bearer ${cfg.token}` } : {});
  return {
    label: `lumbung bucket ${cfg.bucket}`,
    async put(key, body, contentType) {
      const bytes = typeof body === "string" ? new TextEncoder().encode(body) : body;
      const res = await fetchImpl(urlOf(key), {
        method: "PUT",
        headers: { ...auth(), "content-type": contentType, "content-length": String(bytes.byteLength) },
        body: bytes as unknown as RequestInit["body"],
      });
      if (!res.ok) throw new Error(`Lumbung PUT ${key}: HTTP ${res.status} ${(await res.text().catch(() => "")).slice(0, 200)}`);
      await res.body?.cancel();
    },
    async get(key, opts = {}) {
      const headers = auth();
      if (opts.range) headers.range = opts.range;
      if (opts.ifNoneMatch) headers["if-none-match"] = opts.ifNoneMatch;
      return fetchImpl(urlOf(key), { headers });
    },
  };
}

/**
 * Files on disk, with the content type in a `.type` file beside each object. Keys
 * are content hashes, so a hash of the key is a stable ETag.
 */
export function createLocalStore(dir: string): ObjectStore {
  const root = resolve(dir);
  const pathOf = (key: string) => {
    const p = resolve(root, key);
    if (!p.startsWith(root + sep)) throw new Error(`object key escapes the store: ${key}`);
    return p;
  };
  return {
    label: `local ${root}`,
    async put(key, body, contentType) {
      const p = pathOf(key);
      await mkdir(dirname(p), { recursive: true });
      await writeFile(p, body);
      await writeFile(`${p}.type`, contentType);
    },
    async get(key, opts = {}) {
      const p = pathOf(key);
      if (!existsSync(p)) return new Response(null, { status: 404 });
      const size = (await stat(p)).size;
      const type = existsSync(`${p}.type`) ? (await readFile(`${p}.type`, "utf8")).trim() : "application/octet-stream";
      const etag = `"${createHash("sha256").update(key).digest("hex").slice(0, 32)}"`;
      if (opts.ifNoneMatch && matches(opts.ifNoneMatch, etag)) {
        return new Response(null, { status: 304, headers: { etag } });
      }
      const range = opts.range ? parseRange(opts.range, size) : null;
      if (range === "unsatisfiable") {
        return new Response(null, { status: 416, headers: { "content-range": `bytes */${size}` } });
      }
      const [start, end] = range ?? [0, size - 1];
      const headers: Record<string, string> = {
        "content-type": type,
        "content-length": String(Math.max(0, end - start + 1)),
        etag,
      };
      if (range) headers["content-range"] = `bytes ${start}-${end}/${size}`;
      const body = size === 0 ? null : (Readable.toWeb(createReadStream(p, { start, end })) as ReadableStream);
      return new Response(body, { status: range ? 206 : 200, headers });
    },
  };
}

function matches(header: string, etag: string): boolean {
  if (header.trim() === "*") return true;
  return header.split(",").some((t) => t.trim().replace(/^W\//, "") === etag);
}

/**
 * One `bytes=` range: `a-b`, `a-` or `-n`, clamped to the file. Anything else (a
 * list, another unit) is ignored, which RFC 9110 allows, and the whole file goes.
 */
export function parseRange(header: string, size: number): [number, number] | "unsatisfiable" | null {
  const m = /^bytes=(\d*)-(\d*)$/.exec(header.trim());
  if (!m || (m[1] === "" && m[2] === "")) return null;
  if (m[1] === "") {
    const n = Number(m[2]);
    if (n === 0 || size === 0) return "unsatisfiable";
    return [Math.max(0, size - n), size - 1];
  }
  const start = Number(m[1]);
  const end = m[2] === "" ? size - 1 : Math.min(Number(m[2]), size - 1);
  if (start >= size || end < start) return "unsatisfiable";
  return [start, end];
}

/** Where a media object lives: by content hash, so a forwarded photo is stored once. */
export function mediaKey(account: string, sentAt: number, sha256Hex: string): string {
  const d = new Date(sentAt);
  const mm = String(d.getUTCMonth() + 1).padStart(2, "0");
  return `media/${account}/${d.getUTCFullYear()}/${mm}/${sha256Hex}`;
}

/** Where a profile photo lives: by content hash, so an unchanged photo is stored once. */
export function avatarKey(account: string, sha256Hex: string): string {
  return `avatars/${account}/${sha256Hex}`;
}

/** Every key the ingest process writes (mediaKey, avatarKey); wa-api serves only these. */
export const OBJECT_KEY = /^(?:media\/[a-z0-9-]+\/\d{4}\/\d{2}|avatars\/[a-z0-9-]+)\/[a-f0-9]{64}$/;
