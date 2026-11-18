/**
 * wa-hub's HTTP surface: one Hono app over every account (ADR 0002, 0004).
 *
 *   GET  /livez                                  container healthcheck, no database
 *   GET  /health, /health/:account               socket state and freshness, no token
 *
 *   /v1/...       a wa-hub bearer token (tokens.ts), scoped to accounts
 *   /mcp          MCP over streamable HTTP, the same tokens (../mcp/server.ts)
 *   /app/api/...  the same routes for the dashboard, behind Cloudflare Access (access.ts)
 *
 *   GET    /accounts                              the accounts the caller may read
 *   GET    /accounts/:account/chats?tab=&cursor=&limit=
 *   GET    /accounts/:account/chats/:id?before=|around=&limit=
 *   POST   /accounts/:account/chats/:id/state     { state: open|done|snoozed, until? }   triage
 *   POST   /accounts/:account/chats/:id/notes     { body }                               triage
 *   POST   /accounts/:account/chats/:id/refs      { system, ref, url? }                  triage
 *   DELETE /accounts/:account/chats/:id/refs/:ref                                        triage
 *   GET    /accounts/:account/search?q=
 *   GET    /accounts/:account/stats?days=
 *   GET    /accounts/:account/status
 *   GET    /accounts/:account/media/<key>         one object from the account's bucket; Range and If-None-Match pass through
 *   POST   /accounts/:account/media/:id/fetch     download an on-demand file now (ADR 0005)
 *
 * A caller outside an account's list gets 403 with the same body whether the account
 * exists or not. Writes need the triage scope and an actor: `x-actor` for a token,
 * the email for an Access identity. Nothing ever writes to WhatsApp.
 */
import { Hono, type Context, type MiddlewareHandler } from "hono";
import type { Account } from "../shared/accounts.ts";
import { tx, type Db } from "../shared/db.ts";
import { requestMedia } from "../shared/media.ts";
import { OBJECT_KEY, type ObjectStore } from "../shared/objects.ts";
import { createMcp } from "../mcp/server.ts";
import type { MediaReader } from "../mcp/reader.ts";
import type { AccessVerifier } from "./access.ts";
import { chatEvents, chatMessages, counts, externalRefs, getChat, health, listChats, PAGE_SIZE, search, status } from "./queries.ts";
import { stats } from "./stats.ts";
import { can, canRead, type Principal, type Scope, type TokenSource } from "./tokens.ts";

/** One account the app serves: its config, its database and its bucket. */
export type AccountCtx = { account: Account; db: Db; objects: ObjectStore | null };

export type AppOptions = {
  accounts: AccountCtx[];
  tokens: TokenSource;
  /** Cloudflare Access for /app/api. Null turns /app/api off, unless devIdentity is set. */
  access?: AccessVerifier | null;
  /** Dev only: treat /app/api callers as this email, with no Access. Refused when access is set. */
  devIdentity?: string | null;
  /** Reads documents and voice notes for MCP's get_media; null serves images and text only. */
  reader?: MediaReader | null;
  now?: () => number;
  log?: (line: string) => void;
};

type Env = { Variables: { principal: Principal; ctx: AccountCtx; actor: string } };

/** The only keys the ingest process writes (mediaKey, avatarKey); anything else is a 404. */
export const MEDIA_KEY = OBJECT_KEY;
/** What a media answer passes on; nothing else goes back. */
const MEDIA_HEADERS = ["content-type", "content-length", "content-range", "etag"];
const FORBIDDEN = { error: "forbidden" } as const;

export function createApp(opts: AppOptions) {
  const now = opts.now ?? (() => Date.now());
  const log = opts.log ?? ((l) => console.log(l));
  if (opts.access && opts.devIdentity) throw new Error("devIdentity is for dev only and can't be set with Access");
  const byId = new Map(opts.accounts.map((a) => [a.account.id, a]));
  const app = new Hono<Env>();

  app.get("/livez", (c) => c.text("ok"));

  const healthOf = async (a: AccountCtx) => {
    const h = await health(a.db, a.account.id, now());
    // No park reason here: /health takes no token.
    return { ok: h.ok, socket: h.socket, stale: h.stale, socketAt: h.socketAt, heartbeatAt: h.heartbeatAt, lastEventAt: h.lastEventAt };
  };

  app.get("/health", async (c) => {
    try {
      const accounts: Record<string, Awaited<ReturnType<typeof healthOf>>> = {};
      for (const a of opts.accounts) accounts[a.account.id] = await healthOf(a);
      return c.json({ ok: Object.values(accounts).every((h) => h.ok), accounts, now: now() });
    } catch (err) {
      return c.json({ ok: false, error: (err as Error).message }, 503);
    }
  });

  app.get("/health/:account", async (c) => {
    const a = byId.get(c.req.param("account"));
    if (!a) return c.json({ error: "not found" }, 404);
    try {
      return c.json({ ...(await healthOf(a)), now: now() });
    } catch (err) {
      return c.json({ ok: false, error: (err as Error).message }, 503);
    }
  });

  const logged: MiddlewareHandler<Env> = async (c, next) => {
    await next();
    const p = c.get("principal");
    log(`[api] ${c.req.method} ${c.req.path} ${c.res.status} ${p ? `${p.kind}=${p.name}` : "-"}${c.get("actor") ? ` actor=${c.get("actor")}` : ""}`);
  };

  const bearer: MiddlewareHandler<Env> = async (c, next) => {
    if (opts.tokens.count() === 0) return c.json({ error: "no wa-hub tokens are configured" }, 503);
    const got = (c.req.header("authorization") ?? "").replace(/^Bearer\s+/i, "").trim();
    const principal = got ? opts.tokens.verify(got) : null;
    if (!principal) return c.json({ error: "unauthorized" }, 401, { "www-authenticate": 'Bearer realm="wa-hub"' });
    c.set("principal", principal);
    await next();
  };
  app.use("/v1/*", logged, bearer);

  const mcp = createMcp({ accounts: opts.accounts, reader: opts.reader ?? null, now });
  app.all("/mcp", logged, bearer, (c) => {
    const p = c.get("principal");
    return mcp.fetch(c.req.raw, { authInfo: { token: "", clientId: p.name, scopes: [...p.scopes], extra: { principal: p } } });
  });

  app.use("/app/api/*", logged, async (c, next) => {
    let email: string | null = null;
    if (opts.access) {
      const jwt = c.req.header("cf-access-jwt-assertion") ?? "";
      email = jwt ? ((await opts.access.verify(jwt))?.email ?? null) : null;
    } else if (opts.devIdentity) {
      email = opts.devIdentity;
    } else {
      return c.json({ error: "Cloudflare Access is not configured" }, 503);
    }
    if (!email) return c.json({ error: "unauthorized" }, 401);
    c.set("principal", { kind: "access", name: email, accounts: "*", scopes: ["read", "triage"] });
    await next();
  });

  const api = new Hono<Env>();

  api.get("/accounts", async (c) => {
    const p = c.get("principal");
    const visible = opts.accounts.filter((a) => canRead(p, a.account.id));
    const accounts = [];
    for (const a of visible) {
      const { id, label, policy } = a.account;
      accounts.push({
        id,
        label,
        policy: { timezone: policy.timezone, media: policy.media, groups: policy.groups },
        scopes: p.scopes,
        health: await healthOf(a).catch((err) => ({ ok: false, error: (err as Error).message })),
        counts: await counts(a.db, id, now()).catch(() => null),
      });
    }
    return c.json({ accounts, now: now() });
  });

  // Every account route: the caller must hold the account, then it must exist.
  api.use("/accounts/:account/*", async (c, next) => {
    const id = c.req.param("account");
    if (!id || !canRead(c.get("principal"), id)) return c.json(FORBIDDEN, 403);
    const ctx = byId.get(id);
    if (!ctx) return c.json({ error: "not found" }, 404);
    c.set("ctx", ctx);
    await next();
  });

  /** A write: the triage scope and someone to attribute it to. */
  const triage: MiddlewareHandler<Env> = async (c, next) => {
    const p = c.get("principal");
    if (!can(p, c.get("ctx").account.id, "triage" satisfies Scope)) return c.json(FORBIDDEN, 403);
    const actor = p.kind === "access" ? p.name : (c.req.header("x-actor") ?? "").trim().slice(0, 200);
    if (!actor) return c.json({ error: "x-actor is required for writes" }, 400);
    c.set("actor", actor);
    await next();
  };

  const chatOf = async (c: Context<Env>) => {
    const { db, account } = c.get("ctx");
    const id = Number(c.req.param("id"));
    return Number.isInteger(id) ? getChat(db, account.id, id) : null;
  };

  api.get("/accounts/:account/chats", async (c) => {
    const { db, account } = c.get("ctx");
    const tab = c.req.query("tab");
    const t = now();
    const result = await listChats(db, account.id, {
      tab: tab === "all" || tab === "snoozed" ? tab : "unanswered",
      now: t,
      limit: Number(c.req.query("limit")) || 50,
      cursor: c.req.query("cursor") ?? null,
    });
    return c.json({ ...result, counts: await counts(db, account.id, t), now: t });
  });

  api.get("/accounts/:account/chats/:id", async (c) => {
    const { db } = c.get("ctx");
    const chat = await chatOf(c);
    if (!chat) return c.json({ error: "not found" }, 404);
    const before = Number(c.req.query("before")) || null;
    const around = Number(c.req.query("around")) || null;
    const page = await chatMessages(db, chat.id, { before, around, limit: Number(c.req.query("limit")) || PAGE_SIZE });
    return c.json({ chat, ...page, events: await chatEvents(db, chat.id), refs: await externalRefs(db, chat.id), now: now() });
  });

  api.post("/accounts/:account/chats/:id/state", triage, async (c) => {
    const { db, account } = c.get("ctx");
    const chat = await chatOf(c);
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
      await q.run("UPDATE chats SET state = ?, state_at = ?, snoozed_until = ? WHERE id = ?", [state, t, until, chat.id]);
      await q.run("INSERT INTO chat_events (chat_id, kind, body, actor, created_at) VALUES (?, 'state', ?, ?, ?)", [
        chat.id,
        JSON.stringify({ from: chat.state, to: state, until }),
        c.get("actor"),
        t,
      ]);
    });
    return c.json({ chat: await getChat(db, account.id, chat.id) });
  });

  api.post("/accounts/:account/chats/:id/notes", triage, async (c) => {
    const { db } = c.get("ctx");
    const chat = await chatOf(c);
    if (!chat) return c.json({ error: "not found" }, 404);
    const body = (await c.req.json().catch(() => null)) as { body?: string } | null;
    const text = String(body?.body ?? "").trim();
    if (!text || text.length > 4000) return c.json({ error: "a note is 1 to 4000 characters" }, 400);
    await db.run("INSERT INTO chat_events (chat_id, kind, body, actor, created_at) VALUES (?, 'note', ?, ?, ?)", [
      chat.id,
      text,
      c.get("actor"),
      now(),
    ]);
    return c.json({ events: await chatEvents(db, chat.id) });
  });

  api.post("/accounts/:account/chats/:id/refs", triage, async (c) => {
    const { db } = c.get("ctx");
    const chat = await chatOf(c);
    if (!chat) return c.json({ error: "not found" }, 404);
    const body = (await c.req.json().catch(() => null)) as { system?: string; ref?: string; url?: string | null } | null;
    const system = String(body?.system ?? "").trim();
    const ref = String(body?.ref ?? "").trim();
    const url = body?.url == null || body.url === "" ? null : String(body.url);
    if (!/^[a-z0-9][a-z0-9_-]{0,39}$/.test(system)) return c.json({ error: "system is 1 to 40 lowercase letters, digits, - or _" }, 400);
    if (!ref || ref.length > 200) return c.json({ error: "ref is 1 to 200 characters" }, 400);
    if (url != null && (url.length > 2000 || !/^https?:\/\//.test(url))) return c.json({ error: "url must be http(s), up to 2000 characters" }, 400);
    await db.run(
      `INSERT INTO external_refs (chat_id, system, ref, url, actor, created_at) VALUES (?, ?, ?, ?, ?, ?)
       ON CONFLICT (chat_id, system, ref) DO UPDATE SET url = excluded.url`,
      [chat.id, system, ref, url, c.get("actor"), now()],
    );
    return c.json({ refs: await externalRefs(db, chat.id) });
  });

  api.delete("/accounts/:account/chats/:id/refs/:refId", triage, async (c) => {
    const { db } = c.get("ctx");
    const chat = await chatOf(c);
    if (!chat) return c.json({ error: "not found" }, 404);
    const r = await db.run("DELETE FROM external_refs WHERE id = ? AND chat_id = ?", [Number(c.req.param("refId")), chat.id]);
    if (r.changes === 0) return c.json({ error: "not found" }, 404);
    return c.json({ refs: await externalRefs(db, chat.id) });
  });

  api.get("/accounts/:account/search", async (c) => {
    const { db, account } = c.get("ctx");
    const q = (c.req.query("q") ?? "").slice(0, 200);
    return c.json({ q, ...(await search(db, account.id, q)) });
  });

  api.get("/accounts/:account/stats", async (c) => {
    const { db, account } = c.get("ctx");
    return c.json(await stats(db, account.id, { days: Number(c.req.query("days")) || 30, now: now(), policy: account.policy }));
  });

  api.get("/accounts/:account/status", async (c) => {
    const { db, account } = c.get("ctx");
    return c.json({ ...(await status(db, account.id, now())), policy: account.policy });
  });

  api.post("/accounts/:account/media/:id/fetch", async (c) => {
    const { db } = c.get("ctx");
    const id = Number(c.req.param("id"));
    const state = Number.isInteger(id) ? await requestMedia(db, id) : null;
    if (!state) return c.json({ error: "not found" }, 404);
    return c.json({ id, status: state });
  });

  api.get("/accounts/:account/media/*", async (c) => {
    const { account, objects } = c.get("ctx");
    const m = /\/accounts\/[^/]+\/media\/(.+)$/.exec(c.req.path);
    let key: string;
    try {
      key = decodeURIComponent(m?.[1] ?? "");
    } catch {
      return c.json({ error: "not found" }, 404);
    }
    // A key names its account (media/<account>/..., avatars/<account>/...); another
    // account's key is a 404 even before the bucket is asked.
    if (!MEDIA_KEY.test(key) || key.split("/")[1] !== account.id) return c.json({ error: "not found" }, 404);
    if (!objects) return c.json({ error: "the object store is not configured" }, 503);
    const res = await objects.get(key, { range: c.req.header("range"), ifNoneMatch: c.req.header("if-none-match") });
    if (![200, 206, 304, 404, 416].includes(res.status)) {
      // The store's own error (a bad token, Lumbung down) stays in this log.
      log(`[api] media ${account.id} ${key}: store answered ${res.status} ${(await res.text().catch(() => "")).slice(0, 200)}`);
      return c.json({ error: "the object store failed" }, 502);
    }
    const headers = new Headers();
    for (const h of MEDIA_HEADERS) {
      const v = res.headers.get(h);
      if (v) headers.set(h, v);
    }
    // Media is private: never in a shared cache.
    headers.set("cache-control", "private, max-age=86400");
    const withBody = res.status === 200 || res.status === 206;
    if (!withBody) await res.body?.cancel();
    return new Response(withBody ? res.body : null, { status: res.status, headers });
  });

  app.route("/v1", api);
  app.route("/app/api", api);

  app.onError((err, c) => {
    log(`[api] ${c.req.method} ${c.req.path} failed: ${err.stack ?? err.message}`);
    return c.json({ error: "internal error" }, 500);
  });

  return app;
}
