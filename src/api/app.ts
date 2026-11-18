/**
 * The inbox API. Its only caller is vorneo's Worker, which reaches it through the
 * tunnel with a Cloudflare Access service token and this API's bearer token, and
 * names the signed-in owner in `x-vorneo-actor`. Nothing here serves HTML.
 *
 *   GET  /livez                      container healthcheck, no database
 *   GET  /health                     socket state and freshness (Access only, no bearer)
 *   GET  /v1/chats?tab=&cursor=&limit=
 *   GET  /v1/chats/:id?before=|around=&limit=
 *   POST /v1/chats/:id/state        { state: open|done|snoozed, until? }
 *   POST /v1/chats/:id/notes        { body }
 *   GET  /v1/search?q=
 *   GET  /v1/stats?days=
 *   GET  /v1/status
 *   GET  /v1/media/<key>             one object from the bucket (media/ or avatars/); Range and If-None-Match pass through
 */
import { createHash, timingSafeEqual } from "node:crypto";
import { Hono } from "hono";
import { DEFAULT_POLICY, type Policy } from "../shared/accounts.ts";
import { tx, type Db } from "../shared/db.ts";
import { OBJECT_KEY, type ObjectStore } from "../shared/objects.ts";
import { chatEvents, chatMessages, counts, getChat, health, listChats, PAGE_SIZE, search, status } from "./queries.ts";
import { stats } from "./stats.ts";

export type AppOptions = {
  db: Db;
  objects: ObjectStore | null;
  token: string | null;
  /** The account's policy, for the stats' zone and business hours. */
  policy?: Policy;
  now?: () => number;
  log?: (line: string) => void;
};

const digest = (v: string) => createHash("sha256").update(v).digest();

/** The only keys the ingest process writes (mediaKey, avatarKey); anything else is a 404. */
export const MEDIA_KEY = OBJECT_KEY;
/** What vorneo's media route reads from a media answer; nothing else goes back. */
const MEDIA_HEADERS = ["content-type", "content-length", "content-range", "etag"];

export function createApp(opts: AppOptions) {
  const { db, objects } = opts;
  const ACCOUNT_ID = db.account;
  const policy = opts.policy ?? DEFAULT_POLICY;
  const now = opts.now ?? (() => Date.now());
  const log = opts.log ?? ((l) => console.log(l));
  const want = opts.token ? digest(opts.token) : null;
  const app = new Hono<{ Variables: { actor: string } }>();

  app.get("/livez", (c) => c.text("ok"));

  app.get("/health", async (c) => {
    try {
      return c.json(await health(db, ACCOUNT_ID, now()));
    } catch (err) {
      return c.json({ ok: false, error: (err as Error).message }, 503);
    }
  });

  app.use("/v1/*", async (c, next) => {
    if (!want) return c.json({ error: "WA_API_TOKEN is not set" }, 503);
    const got = (c.req.header("authorization") ?? "").replace(/^Bearer\s+/i, "");
    if (!got || !timingSafeEqual(digest(got), want)) return c.json({ error: "unauthorized" }, 401);
    const actor = (c.req.header("x-vorneo-actor") ?? "").trim().slice(0, 200);
    if (c.req.method !== "GET" && !actor) return c.json({ error: "x-vorneo-actor is required for writes" }, 400);
    c.set("actor", actor || "unknown");
    await next();
    log(`[api] ${c.req.method} ${c.req.path} ${c.res.status} actor=${actor || "-"}`);
  });

  app.get("/v1/chats", async (c) => {
    const tab = c.req.query("tab");
    const t = now();
    const result = await listChats(db, ACCOUNT_ID, {
      tab: tab === "all" || tab === "snoozed" ? tab : "unanswered",
      now: t,
      limit: Number(c.req.query("limit")) || 50,
      cursor: c.req.query("cursor") ?? null,
    });
    return c.json({ ...result, counts: await counts(db, ACCOUNT_ID, t), now: t });
  });

  app.get("/v1/chats/:id", async (c) => {
    const id = Number(c.req.param("id"));
    const chat = Number.isInteger(id) ? await getChat(db, ACCOUNT_ID, id) : null;
    if (!chat) return c.json({ error: "not found" }, 404);
    const before = Number(c.req.query("before")) || null;
    const around = Number(c.req.query("around")) || null;
    const page = await chatMessages(db, id, { before, around, limit: Number(c.req.query("limit")) || PAGE_SIZE });
    return c.json({ chat, ...page, events: await chatEvents(db, id), now: now() });
  });

  app.post("/v1/chats/:id/state", async (c) => {
    const id = Number(c.req.param("id"));
    const chat = Number.isInteger(id) ? await getChat(db, ACCOUNT_ID, id) : null;
    if (!chat) return c.json({ error: "not found" }, 404);
    const body = (await c.req.json().catch(() => null)) as { state?: string; until?: number } | null;
    const state = body?.state;
    const t = now();
    if (state !== "open" && state !== "done" && state !== "snoozed") return c.json({ error: "state must be open, done or snoozed" }, 400);
    const until = state === "snoozed" ? Number(body?.until) : null;
    if (state === "snoozed" && (!until || until <= t || until > t + 90 * 86_400_000)) {
      return c.json({ error: "until must be a future time within 90 days" }, 400);
    }
    await tx(db, async (q) => {
      await q.run("UPDATE chats SET state = ?, state_at = ?, snoozed_until = ? WHERE id = ?", [state, t, until, id]);
      await q.run("INSERT INTO chat_events (chat_id, kind, body, actor, created_at) VALUES (?, 'state', ?, ?, ?)", [
        id,
        JSON.stringify({ from: chat.state, to: state, until }),
        c.get("actor"),
        t,
      ]);
    });
    return c.json({ chat: await getChat(db, ACCOUNT_ID, id) });
  });

  app.post("/v1/chats/:id/notes", async (c) => {
    const id = Number(c.req.param("id"));
    const chat = Number.isInteger(id) ? await getChat(db, ACCOUNT_ID, id) : null;
    if (!chat) return c.json({ error: "not found" }, 404);
    const body = (await c.req.json().catch(() => null)) as { body?: string } | null;
    const text = String(body?.body ?? "").trim();
    if (!text || text.length > 4000) return c.json({ error: "a note is 1 to 4000 characters" }, 400);
    await db.run("INSERT INTO chat_events (chat_id, kind, body, actor, created_at) VALUES (?, 'note', ?, ?, ?)", [
      id,
      text,
      c.get("actor"),
      now(),
    ]);
    return c.json({ events: await chatEvents(db, id) });
  });

  app.get("/v1/search", async (c) => {
    const q = (c.req.query("q") ?? "").slice(0, 200);
    return c.json({ q, ...(await search(db, ACCOUNT_ID, q)) });
  });

  app.get("/v1/stats", async (c) => c.json(await stats(db, ACCOUNT_ID, { days: Number(c.req.query("days")) || 30, now: now(), policy })));

  app.get("/v1/status", async (c) => c.json(await status(db, ACCOUNT_ID, now())));

  app.get("/v1/media/*", async (c) => {
    let key: string;
    try {
      key = decodeURIComponent(c.req.path.slice("/v1/media/".length));
    } catch {
      return c.json({ error: "not found" }, 404);
    }
    if (!MEDIA_KEY.test(key)) return c.json({ error: "not found" }, 404);
    if (!objects) return c.json({ error: "the object store is not configured" }, 503);
    const res = await objects.get(key, { range: c.req.header("range"), ifNoneMatch: c.req.header("if-none-match") });
    if (![200, 206, 304, 404, 416].includes(res.status)) {
      // The store's own error (a bad token, Lumbung down) stays in this log.
      log(`[api] media ${key}: store answered ${res.status} ${(await res.text().catch(() => "")).slice(0, 200)}`);
      return c.json({ error: "the object store failed" }, 502);
    }
    const headers = new Headers();
    for (const h of MEDIA_HEADERS) {
      const v = res.headers.get(h);
      if (v) headers.set(h, v);
    }
    const withBody = res.status === 200 || res.status === 206;
    if (!withBody) await res.body?.cancel();
    return new Response(withBody ? res.body : null, { status: res.status, headers });
  });

  app.onError((err, c) => {
    log(`[api] ${c.req.method} ${c.req.path} failed: ${err.stack ?? err.message}`);
    return c.json({ error: "internal error" }, 500);
  });

  return app;
}
