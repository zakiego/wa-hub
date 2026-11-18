/** /mcp: read-only tools over the accounts a token may read, through the real client. */
import assert from "node:assert/strict";
import { describe, it } from "node:test";
import { Client, StreamableHTTPClientTransport } from "@modelcontextprotocol/client";
import { createApp, type AccountCtx } from "../src/api/app.ts";
import { memoryTokens, mintToken } from "../src/api/tokens.ts";
import { createWorkersAiReader, type MediaReader } from "../src/mcp/reader.ts";
import { MAX_TEXT, mediaPlan } from "../src/mcp/server.ts";
import { Store } from "../src/ingest/store.ts";
import { accountOf } from "../src/shared/accounts.ts";
import { createLocalStore, mediaKey } from "../src/shared/objects.ts";
import { at, dmPn, image, key, text, upsert, voice } from "./fixtures.ts";
import { freshDb, tempDir } from "./db.ts";

const NOW = Date.parse("2026-11-13T06:00:00Z");

type Opts = { reader?: MediaReader | null };

async function hub(o: Opts = {}) {
  const ctxs: AccountCtx[] = [];
  for (const [id, policy] of [
    ["vorneo", { media: "all", transcription: "id" }],
    ["personal", { media: "on-demand" }],
  ] as const) {
    const account = accountOf(id, { policy });
    ctxs.push({ account, db: await freshDb(id), objects: createLocalStore(tempDir()) });
  }
  const [v, p] = ctxs as [AccountCtx, AccountCtx];
  const vs = new Store(v.db, v.account.policy);
  await vs.ingest("messages.upsert", upsert([text(dmPn(), "Rumah di Banjarbaru masih ada?", at("2026-11-13T01:00:00Z"), "Bu Rahmah")]), NOW);
  await vs.ingest("messages.upsert", upsert([image(dmPn(), "Foto depan", at("2026-11-13T01:02:00Z"))]), NOW);
  await vs.ingest("messages.upsert", upsert([voice(dmPn(), at("2026-11-13T01:03:00Z"))]), NOW);
  await new Store(p.db, p.account.policy).ingest(
    "messages.upsert",
    upsert([text(key({ remoteJid: "6280000000777@s.whatsapp.net" }), "Rahasia pribadi", at("2026-11-13T02:00:00Z"), "Teman"), image(key({ remoteJid: "6280000000777@s.whatsapp.net" }), null, at("2026-11-13T02:01:00Z"))]),
    NOW,
  );
  const vorneoOnly = mintToken({ name: "vorneo-worker", accounts: ["vorneo"], scopes: ["read"] });
  const all = mintToken({ name: "zaki", accounts: ["*"], scopes: ["read", "triage"] });
  const app = createApp({ accounts: ctxs, tokens: memoryTokens([vorneoOnly.record, all.record]), reader: o.reader ?? null, now: () => NOW, log: () => {} });
  const connect = async (token: string) => {
    const client = new Client({ name: "test", version: "1.0.0" });
    const transport = new StreamableHTTPClientTransport(new URL("http://wa-hub.test/mcp"), {
      requestInit: { headers: { authorization: `Bearer ${token}` } },
      fetch: ((url: string | URL, init?: RequestInit) => app.request(String(url), init)) as never,
    });
    await client.connect(transport);
    return client;
  };
  return { v, p, app, connect, vorneoOnly: vorneoOnly.token, all: all.token };
}

const textOf = (r: any) => (r.content as Array<{ type: string; text?: string }>).filter((c) => c.type === "text").map((c) => c.text).join("\n");
const call = (c: Client, name: string, args: Record<string, unknown> = {}) => c.callTool({ name, arguments: args });

describe("mcp", () => {
  it("needs a token", async () => {
    const h = await hub();
    const res = await h.app.request("/mcp", { method: "POST", headers: { "content-type": "application/json" }, body: "{}" });
    assert.equal(res.status, 401);
    assert.match(res.headers.get("www-authenticate") ?? "", /Bearer/);
  });

  it("offers the six read-only tools, each marked read-only", async () => {
    const h = await hub();
    const c = await h.connect(h.all);
    const { tools } = await c.listTools();
    assert.deepEqual(tools.map((t) => t.name).sort(), ["get_chat", "get_media", "get_stats", "list_accounts", "list_chats", "search_messages"]);
    for (const t of tools) {
      assert.equal(t.annotations?.readOnlyHint, true, t.name);
      assert.equal(t.annotations?.destructiveHint, false, t.name);
      if (t.name !== "list_accounts") assert.ok((t.inputSchema.required ?? []).includes("account"), `${t.name} takes account`);
    }
  });

  it("a vorneo token sees only vorneo, and personal reads like an unknown account", async () => {
    const h = await hub();
    const c = await h.connect(h.vorneoOnly);
    const accounts = textOf(await call(c, "list_accounts"));
    assert.match(accounts, /vorneo/);
    assert.doesNotMatch(accounts, /personal/);
    for (const [tool, args] of [
      ["list_chats", { account: "personal", tab: "all" }],
      ["get_chat", { account: "personal", chat_id: 1 }],
      ["search_messages", { account: "personal", query: "rahasia" }],
      ["get_media", { account: "personal", message_id: 1 }],
      ["get_stats", { account: "personal" }],
    ] as const) {
      const r = await call(c, tool, args);
      assert.equal(r.isError, true, tool);
      assert.match(textOf(r), /No account "personal" for this token/, tool);
    }
    assert.equal(textOf(await call(c, "list_chats", { account: "nobody" })), textOf(await call(c, "list_chats", { account: "personal" })).replace("personal", "nobody"));
    assert.doesNotMatch(textOf(await call(c, "search_messages", { account: "vorneo", query: "rahasia" })), /Rahasia/);
  });

  it("lists, reads and searches a chat, with ids the next tool takes", async () => {
    const h = await hub();
    const c = await h.connect(h.all);
    const list = textOf(await call(c, "list_chats", { account: "vorneo" }));
    const chatId = Number(/\[chat (\d+)\]/.exec(list)![1]);
    assert.match(list, /\(\+6280000000101\)/);
    assert.match(list, /waiting since 2026-11-13 09:00/, "times in WITA");
    const chat = textOf(await call(c, "get_chat", { account: "vorneo", chat_id: chatId }));
    assert.match(chat, /Rumah di Banjarbaru masih ada\?/);
    assert.match(chat, /\[image, pending\] Foto depan/);
    const hits = textOf(await call(c, "search_messages", { account: "vorneo", query: "banjar" }));
    assert.match(hits, new RegExp(`\\[chat ${chatId}, message \\d+\\]`));
    assert.match(hits, /\*\*Banjarbaru\*\*/);
    const missing = await call(c, "get_chat", { account: "vorneo", chat_id: 9999 });
    assert.equal(missing.isError, true);
    const stats = textOf(await call(c, "get_stats", { account: "vorneo", days: 7 }));
    assert.match(stats, /In 3, out 0/);
  });

  it("returns an image inline, and asks for an on-demand file before it can", async () => {
    const h = await hub();
    const c = await h.connect(h.all);
    const img = (await h.v.db.get<{ id: number; message_id: number }>("SELECT id, message_id FROM media WHERE kind = 'image'"))!;
    const k = mediaKey("vorneo", NOW, "e".repeat(64));
    await h.v.objects!.put(k, new Uint8Array([0x89, 0x50, 0x4e, 0x47]), "image/png");
    await h.v.db.run("UPDATE media SET status = 'stored', object_key = ?, mime = 'image/png' WHERE id = ?", [k, img.id]);
    const r = await call(c, "get_media", { account: "vorneo", message_id: img.message_id });
    const parts = r.content as Array<{ type: string; mimeType?: string; data?: string }>;
    assert.deepEqual(parts.map((p) => p.type), ["text", "image"]);
    assert.equal(parts[1]!.mimeType, "image/png");
    assert.equal(parts[1]!.data, Buffer.from([0x89, 0x50, 0x4e, 0x47]).toString("base64"));

    const deferred = (await h.p.db.get<{ id: number; message_id: number }>("SELECT id, message_id FROM media"))!;
    const first = textOf(await call(c, "get_media", { account: "personal", message_id: deferred.message_id }));
    assert.match(first, /asked for it now/);
    assert.equal((await h.p.db.get<{ status: string }>("SELECT status FROM media"))!.status, "pending");

    const plain = (await h.v.db.get<{ id: number }>("SELECT id FROM messages WHERE type = 'text'"))!;
    assert.match(textOf(await call(c, "get_media", { account: "vorneo", message_id: plain.id })), /no attachment/);
  });

  it("transcribes a voice note through the reader in the account's language, and says so when there's none", async () => {
    const calls: string[] = [];
    const reader: MediaReader = {
      transcribe: async (_b, mime, lang) => (calls.push(`${mime}:${lang}`), "Pak, rumahnya masih ada?"),
      toMarkdown: async () => "",
    };
    for (const withReader of [true, false]) {
      const h = await hub({ reader: withReader ? reader : null });
      const c = await h.connect(h.all);
      const vn = (await h.v.db.get<{ id: number; message_id: number }>("SELECT id, message_id FROM media WHERE kind = 'audio'"))!;
      const k = mediaKey("vorneo", NOW, "f".repeat(64));
      await h.v.objects!.put(k, new Uint8Array([1, 2, 3]), "audio/ogg; codecs=opus");
      await h.v.db.run("UPDATE media SET status = 'stored', object_key = ? WHERE id = ?", [k, vn.id]);
      const out = textOf(await call(c, "get_media", { account: "vorneo", message_id: vn.message_id }));
      if (withReader) {
        assert.match(out, /Transcript \(automatic, may be wrong\):\nPak, rumahnya masih ada\?/);
        assert.deepEqual(calls, ["audio/ogg:id"]);
      } else assert.match(out, /No reader is configured/);
    }
  });

  it("cuts a long chat by whole messages and says how to get the rest", async () => {
    const h = await hub();
    const c = await h.connect(h.all);
    const s = new Store(h.v.db);
    const long = "panjang ".repeat(1000);
    const msgs = Array.from({ length: 30 }, (_, i) => text(key({ remoteJid: "6280000000888@s.whatsapp.net" }), `${i} ${long}`, at("2026-11-12T01:00:00Z") + i * 60));
    await s.ingest("messages.upsert", upsert(msgs, "append"), NOW);
    const chatId = Number((await h.v.db.get<{ id: number }>("SELECT id FROM chats WHERE wa_id = '6280000000888'"))!.id);
    const out = textOf(await call(c, "get_chat", { account: "vorneo", chat_id: chatId, limit: 30 }));
    assert.ok(out.length <= MAX_TEXT, `${out.length}`);
    assert.match(out, /\[cut: \d+ older messages/);
    assert.match(out, /Older: call again with before=\d+/);
    assert.match(out, /29 panjang/, "the newest message is kept");
  });
});

describe("media plans and the Workers AI reader", () => {
  it("picks a plan from the mime type", () => {
    assert.equal(mediaPlan("image/jpeg"), "image");
    assert.equal(mediaPlan("audio/ogg; codecs=opus"), "audio");
    assert.equal(mediaPlan("application/pdf"), "document");
    assert.equal(mediaPlan("text/csv"), "text");
    assert.equal(mediaPlan("video/mp4"), "none");
    assert.equal(mediaPlan(null), "none");
  });

  it("calls Whisper and toMarkdown over the REST API", async () => {
    const seen: Array<{ url: string; auth: string | null }> = [];
    const fake = (async (url: string, init: RequestInit) => {
      seen.push({ url, auth: new Headers(init.headers).get("authorization") });
      if (url.endsWith("/tomarkdown")) return Response.json({ result: [{ format: "markdown", data: "# a.pdf\n\nIsi kontrak" }] });
      return Response.json({ result: { text: " halo " } });
    }) as unknown as typeof fetch;
    const r = createWorkersAiReader({ account: "acc", token: "tok", fetchImpl: fake });
    assert.equal(await r.transcribe(new Uint8Array([1]), "audio/ogg", "id"), "halo");
    assert.equal(await r.toMarkdown(new Uint8Array([1]), "application/pdf", "a.pdf"), "# a.pdf\n\nIsi kontrak");
    assert.deepEqual(seen.map((s) => s.url), [
      "https://api.cloudflare.com/client/v4/accounts/acc/ai/run/@cf/openai/whisper-large-v3-turbo",
      "https://api.cloudflare.com/client/v4/accounts/acc/ai/tomarkdown",
    ]);
    assert.ok(seen.every((s) => s.auth === "Bearer tok"));
  });
});
