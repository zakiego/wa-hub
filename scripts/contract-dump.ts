/**
 * Throwaway (deleted with the Node backend): records what the Node app answers, so
 * the Go port can be checked against it byte for byte (ADR 0007).
 *
 *   node scripts/contract-dump.ts
 *
 * Seeds internal/httpapi/testdata/contract/inbox.db with scripts/seed-demo.ts at a
 * fixed time, then calls the Node app for every GET route and the error answers,
 * and writes each answer as testdata/contract/<name>.json. All data is synthetic.
 */
import { createHash } from "node:crypto";
import { mkdirSync, readdirSync, rmSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { createApp } from "../src/api/app.ts";
import { memoryTokens, mintToken } from "../src/api/tokens.ts";
import { accountOf } from "../src/shared/accounts.ts";
import { openDb } from "../src/shared/db.ts";
import { createLocalStore } from "../src/shared/objects.ts";

const DIR = "internal/httpapi/testdata/contract";
const FIXED = Date.parse("2026-11-13T06:00:00Z"); // 14:00 WITA
const ACCOUNT = "vorneo";
const DEV = "dev@example.com";

rmSync(DIR, { recursive: true, force: true });
mkdirSync(DIR, { recursive: true });
const dbPath = join(DIR, "inbox.db");

// The seed reads Date.now() once at the top; pin it, then run the seed as it is.
const realNow = Date.now;
Date.now = () => FIXED;
process.argv = [process.argv[0]!, "scripts/seed-demo.ts", "--account", ACCOUNT, dbPath];
await import("./seed-demo.ts");
Date.now = realNow;

const db = await openDb(dbPath, { id: ACCOUNT, label: "Vorneo" });
await db.run("PRAGMA wal_checkpoint(TRUNCATE)");

const minted = mintToken({ name: "contract", accounts: [ACCOUNT], scopes: ["read", "triage"], now: FIXED });
const app = createApp({
  accounts: [{ account: accountOf(ACCOUNT), db, objects: createLocalStore(join(DIR, "media-store")) }],
  tokens: memoryTokens([minted.record]),
  devIdentity: DEV,
  now: () => FIXED,
  log: () => {},
});

const chatId = async (waId: string) => Number((await db.get("SELECT id FROM chats WHERE wa_id = ?", [waId]))!.id);
const plain = await chatId("6280000000201");
const withMedia = await chatId("6280000000203");
const edited = await chatId("6280000000206");
const editedMsgs = (await db.all("SELECT id FROM messages WHERE chat_id = ? AND type != 'reaction' ORDER BY sent_at, id", [edited])).map((r) =>
  Number(r.id),
);
const mediaMsg = Number((await db.get("SELECT message_id FROM media WHERE kind = 'image' ORDER BY id LIMIT 1"))!.message_id);
const imageKey = String((await db.get("SELECT object_key FROM media WHERE kind = 'image' AND object_key IS NOT NULL LIMIT 1"))!.object_key);
const avatarKey = String((await db.get("SELECT avatar_key FROM chats WHERE avatar_key IS NOT NULL ORDER BY id LIMIT 1"))!.avatar_key);

const all1 = await app.request(`/v1/accounts/${ACCOUNT}/chats?tab=all&limit=5`, { headers: { authorization: `Bearer ${minted.token}` } });
const allCursor = ((await all1.json()) as { nextCursor: string }).nextCursor;

type Req = { name: string; method?: string; path: string; headers?: Record<string, string>; body?: string; auth?: boolean };
const A = `/v1/accounts/${ACCOUNT}`;
const requests: Req[] = [
  { name: "livez", path: "/livez", auth: false },
  { name: "health", path: "/health", auth: false },
  { name: "health-account", path: `/health/${ACCOUNT}`, auth: false },
  { name: "health-unknown", path: "/health/nope", auth: false },
  { name: "accounts", path: "/v1/accounts" },
  { name: "chats-unanswered", path: `${A}/chats` },
  { name: "chats-unanswered-page1", path: `${A}/chats?tab=unanswered&limit=2` },
  { name: "chats-unanswered-page2", path: `${A}/chats?tab=unanswered&limit=2&cursor=2` },
  { name: "chats-all", path: `${A}/chats?tab=all` },
  { name: "chats-all-page1", path: `${A}/chats?tab=all&limit=5` },
  { name: "chats-all-page2", path: `${A}/chats?tab=all&limit=5&cursor=${encodeURIComponent(allCursor)}` },
  { name: "chats-snoozed", path: `${A}/chats?tab=snoozed` },
  { name: "chats-bad-tab", path: `${A}/chats?tab=nope&limit=abc` },
  { name: "chat-plain", path: `${A}/chats/${plain}` },
  { name: "chat-media", path: `${A}/chats/${withMedia}` },
  { name: "chat-edited", path: `${A}/chats/${edited}` },
  { name: "chat-around", path: `${A}/chats/${edited}?around=${editedMsgs[2]}&limit=2` },
  { name: "chat-before", path: `${A}/chats/${edited}?before=${editedMsgs[3]}&limit=2` },
  { name: "chat-media-poll", path: `${A}/chats/${withMedia}?around=${mediaMsg}&limit=1` },
  { name: "chat-float-id", path: `${A}/chats/${plain}.0` },
  { name: "chat-not-found", path: `${A}/chats/999999` },
  { name: "chat-bad-id", path: `${A}/chats/abc` },
  { name: "search-word", path: `${A}/search?q=rumah` },
  { name: "search-prefix", path: `${A}/search?q=${encodeURIComponent("rumah banjar")}` },
  { name: "search-number", path: `${A}/search?q=${encodeURIComponent("0800-0000-0203")}` },
  { name: "search-quote", path: `${A}/search?q=${encodeURIComponent('"harga')}` },
  { name: "search-empty", path: `${A}/search?q=` },
  { name: "stats", path: `${A}/stats?days=30` },
  { name: "stats-7", path: `${A}/stats?days=7` },
  { name: "status", path: `${A}/status` },
  { name: "media", path: `${A}/media/${imageKey}` },
  { name: "media-range", path: `${A}/media/${imageKey}`, headers: { range: "bytes=0-99" } },
  { name: "media-range-bad", path: `${A}/media/${imageKey}`, headers: { range: "bytes=99999999-" } },
  { name: "media-etag", path: `${A}/media/${imageKey}`, headers: { "if-none-match": `"${createHash("sha256").update(imageKey).digest("hex").slice(0, 32)}"` } },
  { name: "media-avatar", path: `${A}/media/${avatarKey}` },
  { name: "media-other-account", path: `${A}/media/${imageKey.replace(`/${ACCOUNT}/`, "/other/")}` },
  { name: "media-bad-key", path: `${A}/media/nope` },
  { name: "media-missing", path: `${A}/media/media/${ACCOUNT}/2026/11/${"c".repeat(64)}` },
  { name: "unauthorized", path: `${A}/chats`, auth: false },
  { name: "unauthorized-wrong", path: `${A}/chats`, headers: { authorization: "Bearer wah_aaaaaaaaaaaa_bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb" }, auth: false },
  { name: "forbidden-unknown", path: "/v1/accounts/nope/chats" },
  { name: "write-no-actor", method: "POST", path: `${A}/chats/${plain}/notes`, body: JSON.stringify({ body: "x" }) },
  { name: "write-bad-state", method: "POST", path: `${A}/chats/${plain}/state`, headers: { "x-actor": "contract" }, body: JSON.stringify({ state: "nope" }) },
  { name: "app-accounts", path: "/app/api/accounts", auth: false },
  { name: "app-chats", path: `/app/api/accounts/${ACCOUNT}/chats?tab=all&limit=3`, auth: false },
];

const KEEP = ["content-type", "www-authenticate", "cache-control", "content-range", "etag"];
for (const r of requests) {
  const headers: Record<string, string> = { ...(r.headers ?? {}) };
  if (r.auth !== false) headers.authorization = `Bearer ${minted.token}`;
  if (r.body) headers["content-type"] = "application/json";
  const res = await app.request(r.path, { method: r.method ?? "GET", headers, body: r.body });
  const kept: Record<string, string | null> = {};
  for (const h of KEEP) kept[h] = res.headers.get(h);
  const type = res.headers.get("content-type") ?? "";
  const bytes = Buffer.from(await res.arrayBuffer());
  const out: Record<string, unknown> = { request: { method: r.method ?? "GET", path: r.path, headers, body: r.body ?? null }, status: res.status, headers: kept };
  if (type.startsWith("application/json")) out.body = JSON.parse(bytes.toString("utf8"));
  else if (type.startsWith("text/")) out.text = bytes.toString("utf8");
  else {
    out.bodyLength = bytes.length;
    out.bodySha256 = createHash("sha256").update(bytes).digest("hex");
  }
  writeFileSync(join(DIR, `${r.name}.json`), `${JSON.stringify(out, null, 2)}\n`);
}

writeFileSync(
  join(DIR, "fixed.json"),
  `${JSON.stringify({ now: FIXED, account: ACCOUNT, devIdentity: DEV, token: minted.token, record: minted.record }, null, 2)}\n`,
);
db.close();
for (const f of readdirSync(DIR)) if (f.endsWith("-wal") || f.endsWith("-shm")) rmSync(join(DIR, f));
console.log(`wrote ${requests.length} goldens to ${DIR}`);
