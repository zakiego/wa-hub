/** ADR 0004: tokens scoped to accounts, and Cloudflare Access for the dashboard. */
import assert from "node:assert/strict";
import { generateKeyPairSync, sign, type KeyObject } from "node:crypto";
import { writeFileSync } from "node:fs";
import { join } from "node:path";
import { describe, it } from "node:test";
import { createAccessVerifier } from "../src/api/access.ts";
import { createApp, type AccountCtx } from "../src/api/app.ts";
import { fileTokens, memoryTokens, mintToken, parseTokens, writeTokens, type Scope } from "../src/api/tokens.ts";
import { Store } from "../src/ingest/store.ts";
import { accountOf } from "../src/shared/accounts.ts";
import { createLocalStore } from "../src/shared/objects.ts";
import { at, dmPn, image, key, text, upsert } from "./fixtures.ts";
import { freshDb, tempDir } from "./db.ts";

const NOW = Date.parse("2026-11-13T06:00:00Z");

async function hub() {
  const ctxs: AccountCtx[] = [];
  for (const [id, media] of [["vorneo", "all"], ["personal", "on-demand"]] as const) {
    const account = accountOf(id, { policy: { media } });
    ctxs.push({ account, db: await freshDb(id), objects: createLocalStore(tempDir()) });
  }
  const [v, p] = ctxs as [AccountCtx, AccountCtx];
  await new Store(v.db).ingest("messages.upsert", upsert([text(dmPn(), "Rumah masih ada?", at("2026-11-13T01:00:00Z"))]), NOW);
  await new Store(p.db, p.account.policy).ingest(
    "messages.upsert",
    upsert([text(key({ remoteJid: "6280000000777@s.whatsapp.net" }), "Rahasia pribadi", at("2026-11-13T02:00:00Z")), image(dmPn(), "Foto", at("2026-11-13T02:05:00Z"))]),
    NOW,
  );
  const mint = (accounts: string[], scopes: Scope[] = ["read"], name = "t") => mintToken({ name, accounts, scopes });
  const vorneoRead = mint(["vorneo"], ["read"], "vorneo-worker");
  const vorneoTriage = mint(["vorneo"], ["read", "triage"]);
  const everything = mint(["*"], ["read"], "zaki-agent");
  const tokens = memoryTokens([vorneoRead.record, vorneoTriage.record, everything.record]);
  const logs: string[] = [];
  const app = createApp({ accounts: ctxs, tokens, now: () => NOW, log: (l) => logs.push(l) });
  const call = async (path: string, token: string, init: RequestInit = {}) => {
    const headers = new Headers(init.headers);
    headers.set("authorization", `Bearer ${token}`);
    if (init.body) headers.set("content-type", "application/json");
    const res = await app.request(path, { ...init, headers });
    return { status: res.status, body: (await res.json().catch(() => null)) as any };
  };
  return { v, p, app, call, logs, vorneoRead: vorneoRead.token, vorneoTriage: vorneoTriage.token, everything: everything.token };
}

describe("token scopes", () => {
  it("a vorneo token gets 403 on personal, on every route, and never sees its rows", async () => {
    const h = await hub();
    assert.equal((await h.call("/v1/accounts/vorneo/chats?tab=all", h.vorneoRead)).status, 200);
    for (const path of [
      "/v1/accounts/personal/chats?tab=all",
      "/v1/accounts/personal/chats/1",
      "/v1/accounts/personal/search?q=rahasia",
      "/v1/accounts/personal/stats",
      "/v1/accounts/personal/status",
      `/v1/accounts/personal/media/media/personal/2026/11/${"a".repeat(64)}`,
    ]) {
      const r = await h.call(path, h.vorneoRead);
      assert.deepEqual([r.status, r.body], [403, { error: "forbidden" }], path);
    }
    assert.equal((await h.call("/v1/accounts/personal/media/1/fetch", h.vorneoRead, { method: "POST" })).status, 403);
    const search = await h.call("/v1/accounts/vorneo/search?q=rahasia", h.vorneoRead);
    assert.equal(search.body.messages.length, 0);
  });

  it("answers an account that doesn't exist exactly like one it may not read", async () => {
    const h = await hub();
    const missing = await h.call("/v1/accounts/nobody/chats", h.vorneoRead);
    const hidden = await h.call("/v1/accounts/personal/chats", h.vorneoRead);
    assert.deepEqual(missing, hidden);
    // A token for every account learns only that it doesn't exist.
    assert.equal((await h.call("/v1/accounts/nobody/chats", h.everything)).status, 404);
  });

  it("lists only the accounts a token may read", async () => {
    const h = await hub();
    const mine = await h.call("/v1/accounts", h.vorneoRead);
    assert.deepEqual(mine.body.accounts.map((a: any) => a.id), ["vorneo"]);
    assert.deepEqual(mine.body.accounts[0].scopes, ["read"]);
    assert.equal(mine.body.accounts[0].counts.unanswered, 1);
    const all = await h.call("/v1/accounts", h.everything);
    assert.deepEqual(all.body.accounts.map((a: any) => a.id), ["vorneo", "personal"]);
    assert.equal(all.body.accounts[1].policy.media, "on-demand");
  });

  it("needs the triage scope and an x-actor to write", async () => {
    const h = await hub();
    const id = (await h.call("/v1/accounts/vorneo/chats", h.vorneoRead)).body.chats[0].id;
    const note = (token: string, actor?: string) =>
      h.call(`/v1/accounts/vorneo/chats/${id}/notes`, token, {
        method: "POST",
        headers: actor ? { "x-actor": actor } : {},
        body: JSON.stringify({ body: "Survei Sabtu" }),
      });
    assert.equal((await note(h.vorneoRead, "a@b")).status, 403, "read only");
    assert.equal((await note(h.everything, "a@b")).status, 403, "every account, but read only");
    assert.equal((await note(h.vorneoTriage)).status, 400, "no actor");
    const ok = await note(h.vorneoTriage, "owner@vorneo.id");
    assert.equal(ok.status, 200);
    assert.equal(ok.body.events[0].actor, "owner@vorneo.id");
    assert.ok(h.logs.some((l) => l.includes("POST") && l.includes("actor=owner@vorneo.id")));
  });

  it("keeps external refs per chat, triage only", async () => {
    const h = await hub();
    const id = (await h.call("/v1/accounts/vorneo/chats", h.vorneoRead)).body.chats[0].id;
    const add = (body: unknown, token = h.vorneoTriage) =>
      h.call(`/v1/accounts/vorneo/chats/${id}/refs`, token, { method: "POST", headers: { "x-actor": "worker" }, body: JSON.stringify(body) });
    assert.equal((await add({ system: "vorneo", ref: "deal-42" }, h.vorneoRead)).status, 403);
    assert.equal((await add({ system: "Vorneo!", ref: "x" })).status, 400);
    assert.equal((await add({ system: "vorneo", ref: "deal-42", url: "javascript:alert(1)" })).status, 400);
    const r = await add({ system: "vorneo", ref: "deal-42", url: "https://vorneo.id/admin/deals/42" });
    assert.deepEqual(
      r.body.refs.map((x: any) => [x.system, x.ref, x.url, x.actor]),
      [["vorneo", "deal-42", "https://vorneo.id/admin/deals/42", "worker"]],
    );
    await add({ system: "vorneo", ref: "deal-42", url: "https://vorneo.id/d/42" });
    const chat = await h.call(`/v1/accounts/vorneo/chats/${id}`, h.vorneoRead);
    assert.deepEqual(chat.body.refs.map((x: any) => x.url), ["https://vorneo.id/d/42"], "one ref, updated in place");
    assert.equal(chat.body.chat.dealRef, undefined, "no client columns (ADR 0006)");
    const del = await h.call(`/v1/accounts/vorneo/chats/${id}/refs/${r.body.refs[0].id}`, h.vorneoTriage, { method: "DELETE", headers: { "x-actor": "worker" } });
    assert.deepEqual(del.body.refs, []);
  });

  it("serves only keys that name the account, and fetches on-demand media when asked", async () => {
    const h = await hub();
    const vKey = `media/vorneo/2026/11/${"a".repeat(64)}`;
    await h.p.objects!.put(vKey, "x", "text/plain");
    // Even an object sitting in personal's bucket under a vorneo key isn't served there.
    assert.equal((await h.app.request(`/v1/accounts/personal/media/${vKey}`, { headers: { authorization: `Bearer ${h.everything}` } })).status, 404);

    const media = (await h.p.db.get<{ id: number; status: string }>("SELECT id, status FROM media"))!;
    assert.equal(media.status, "deferred");
    const r = await h.call(`/v1/accounts/personal/media/${media.id}/fetch`, h.everything, { method: "POST" });
    assert.deepEqual(r.body, { id: media.id, status: "pending" });
    assert.equal((await h.call("/v1/accounts/personal/media/999/fetch", h.everything, { method: "POST" })).status, 404);
  });
});

describe("token file", () => {
  it("is re-read when it changes, so a revoke needs no restart", async () => {
    const path = join(tempDir(), "tokens.json");
    const a = mintToken({ name: "a", accounts: ["vorneo"], scopes: ["read"] });
    const b = mintToken({ name: "b", accounts: ["personal"], scopes: ["read"] });
    const src = fileTokens(path);
    assert.equal(src.count(), 0, "no file, no tokens");
    writeTokens(path, [a.record]);
    assert.equal(src.verify(a.token)?.name, "a");
    assert.equal(src.verify(b.token), null);
    writeTokens(path, [a.record, b.record]);
    assert.equal(src.verify(b.token)?.name, "b");
    writeTokens(path, [b.record]);
    assert.equal(src.verify(a.token), null, "revoked");
  });

  it("stores only a hash, and refuses a wrong secret for a known id", () => {
    const { token, record } = mintToken({ name: "a", accounts: ["vorneo"], scopes: ["read"] });
    assert.ok(!JSON.stringify(record).includes(token.split("_").slice(2).join("_")));
    const src = memoryTokens([record]);
    assert.equal(src.verify(`${token.slice(0, -1)}${token.endsWith("A") ? "B" : "A"}`), null);
    assert.equal(src.verify("wah_short"), null);
    assert.deepEqual(parseTokens(""), []);
    const path = join(tempDir(), "bad.json");
    writeFileSync(path, "[]");
    assert.throws(() => fileTokens(path).count(), /expected/);
  });
});

/** A signed Access JWT, the way Cloudflare sends it. */
function accessJwt(key: KeyObject, claims: Record<string, unknown>, kid = "k1") {
  const enc = (o: unknown) => Buffer.from(JSON.stringify(o)).toString("base64url");
  const head = `${enc({ alg: "RS256", kid, typ: "JWT" })}.${enc(claims)}`;
  return `${head}.${sign("RSA-SHA256", Buffer.from(head), key).toString("base64url")}`;
}

describe("Cloudflare Access for /app/api", () => {
  const TEAM = "zakiego.cloudflareaccess.com";
  const AUD = "aud-tag-123";
  const { privateKey, publicKey } = generateKeyPairSync("rsa", { modulusLength: 2048 });
  const other = generateKeyPairSync("rsa", { modulusLength: 2048 });
  const certs = { keys: [{ ...publicKey.export({ format: "jwk" }), kid: "k1", alg: "RS256" }] };
  let certFetches = 0;
  const fetchImpl = (async (url: string) => {
    certFetches++;
    assert.equal(url, `https://${TEAM}/cdn-cgi/access/certs`);
    return new Response(JSON.stringify(certs), { headers: { "content-type": "application/json" } });
  }) as unknown as typeof fetch;
  const good = { aud: [AUD], iss: `https://${TEAM}`, exp: NOW / 1000 + 600, email: "Zaki@Example.com" };

  async function withAccess(emails?: string[]) {
    const h = await hub();
    const access = createAccessVerifier({ teamDomain: TEAM, aud: AUD, emails, fetchImpl, now: () => NOW });
    const app = createApp({ accounts: [{ account: accountOf("vorneo"), db: h.v.db, objects: h.v.objects }], tokens: memoryTokens([]), access, now: () => NOW, log: () => {} });
    const get = (path: string, jwt?: string) => app.request(path, { headers: jwt ? { "cf-access-jwt-assertion": jwt } : {} });
    return { app, get };
  }

  it("lets a valid identity read and triage, and attributes writes to its email", async () => {
    const { app, get } = await withAccess(["zaki@example.com"]);
    const jwt = accessJwt(privateKey, good);
    const list = await get("/app/api/accounts/vorneo/chats", jwt);
    assert.equal(list.status, 200);
    const id = ((await list.json()) as any).chats[0].id;
    const note = await app.request(`/app/api/accounts/vorneo/chats/${id}/notes`, {
      method: "POST",
      headers: { "cf-access-jwt-assertion": jwt, "content-type": "application/json", "x-actor": "spoofed" },
      body: JSON.stringify({ body: "dari dashboard" }),
    });
    assert.equal(((await note.json()) as any).events[0].actor, "zaki@example.com");
  });

  it("refuses a missing, forged, expired, wrong-audience or unlisted token", async () => {
    const { get } = await withAccess(["zaki@example.com"]);
    assert.equal((await get("/app/api/accounts")).status, 401);
    assert.equal((await get("/app/api/accounts", "not.a.jwt")).status, 401);
    assert.equal((await get("/app/api/accounts", accessJwt(other.privateKey, good))).status, 401, "forged");
    assert.equal((await get("/app/api/accounts", accessJwt(privateKey, { ...good, exp: NOW / 1000 - 1 }))).status, 401, "expired");
    assert.equal((await get("/app/api/accounts", accessJwt(privateKey, { ...good, aud: ["other"] }))).status, 401, "audience");
    assert.equal((await get("/app/api/accounts", accessJwt(privateKey, { ...good, iss: "https://evil.cloudflareaccess.com" }))).status, 401, "issuer");
    assert.equal((await get("/app/api/accounts", accessJwt(privateKey, { ...good, email: "someone@else.com" }))).status, 401, "not in ACCESS_EMAILS");
    assert.equal((await get("/app/api/accounts", accessJwt(privateKey, good, "unknown-kid"))).status, 401, "unknown key");
  });

  it("caches the team's keys instead of fetching them per request", async () => {
    const { get } = await withAccess();
    const before = certFetches;
    for (let i = 0; i < 5; i++) assert.equal((await get("/app/api/accounts", accessJwt(privateKey, good))).status, 200);
    assert.equal(certFetches - before, 1);
  });

  it("keeps a bearer token out of /app/api and an Access identity out of /v1", async () => {
    const h = await hub();
    assert.equal((await h.call("/app/api/accounts", h.everything)).status, 503, "no Access configured: /app/api is off");
    const { get } = await withAccess();
    assert.equal((await get("/v1/accounts", accessJwt(privateKey, good))).status, 503, "no tokens configured");
  });

  it("allows a dev identity only without Access", async () => {
    const h = await hub();
    const dev = createApp({ accounts: [h.v], tokens: memoryTokens([]), devIdentity: "dev@local", log: () => {} });
    assert.equal((await dev.request("/app/api/accounts")).status, 200);
    const access = createAccessVerifier({ teamDomain: TEAM, aud: AUD, fetchImpl });
    assert.throws(() => createApp({ accounts: [h.v], tokens: memoryTokens([]), access, devIdentity: "dev@local" }), /dev only/);
  });
});

describe("health without a token", () => {
  it("reports every account, with no park reason", async () => {
    const h = await hub();
    await new Store(h.p.db).setSocket("parked", "logged out: the phone unlinked this device", NOW);
    const res = await h.app.request("/health");
    const body = (await res.json()) as any;
    assert.equal(body.ok, false);
    assert.deepEqual(Object.keys(body.accounts), ["vorneo", "personal"]);
    assert.equal(body.accounts.personal.socket, "parked");
    assert.ok(!JSON.stringify(body).includes("unlinked"));
    assert.equal((await h.app.request("/health/nobody")).status, 404);
  });
});
