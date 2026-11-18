/**
 * wa-hub over MCP (streamable HTTP at /mcp, stateless): read-only tools over the
 * accounts a token may read. Same bearer tokens as /v1 (ADR 0004). No tool writes:
 * not to WhatsApp, not to triage state. Every tool but list_accounts takes `account`.
 *
 * Results are capped like Lumbung's MCP: a row limit per call (default and max per
 * tool) and about 64 KB of text. When a result is cut it says so and says how to
 * get the rest, and it is cut by dropping whole rows, never mid-row.
 */
import { createMcpHandler, McpServer, type McpRequestContext } from "@modelcontextprotocol/server";
import * as z from "zod/v4";
import type { AccountCtx } from "../api/app.ts";
import { chatEvents, chatMessages, counts, externalRefs, getChat, health, listChats, search, status, type ChatItem, type MessageItem } from "../api/queries.ts";
import { stats } from "../api/stats.ts";
import { canRead, type Principal } from "../api/tokens.ts";
import { requestMedia } from "../shared/media.ts";
import { offsetMs } from "../shared/tz.ts";
import type { MediaReader } from "./reader.ts";

export const MAX_TEXT = 64_000;
/** Largest file each plan reads. An image past 3.75 MB is past the API's 5 MB once in base64. */
export const MEDIA_MAX_BYTES = { image: 3_750_000, document: 10_000_000, text: 1_000_000, audio: 10_000_000 } as const;
/** Read text is cut here, under the 50,000 characters Claude Code hands a model whole. */
export const MEDIA_TEXT_MAX = 40_000;

const IMAGE_MIMES = new Set(["image/jpeg", "image/png", "image/webp", "image/gif"]);
const DOCUMENT_MIMES = new Set([
  "application/pdf",
  "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
  "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
  "application/vnd.ms-excel",
  "application/vnd.oasis.opendocument.text",
  "application/vnd.oasis.opendocument.spreadsheet",
]);

export type MediaPlan = keyof typeof MEDIA_MAX_BYTES | "none";

export const baseMime = (mime: string | null | undefined) => (mime ?? "").split(";")[0]!.trim().toLowerCase();

export function mediaPlan(mime: string | null | undefined): MediaPlan {
  const m = baseMime(mime);
  if (IMAGE_MIMES.has(m)) return "image";
  if (DOCUMENT_MIMES.has(m)) return "document";
  if (m.startsWith("text/") || m === "application/json") return "text";
  if (m.startsWith("audio/")) return "audio";
  return "none";
}

export const clipText = (text: string) =>
  text.length > MEDIA_TEXT_MAX ? `${text.slice(0, MEDIA_TEXT_MAX)}\n\n[cut: ${text.length} characters, these are the first ${MEDIA_TEXT_MAX}]` : text;

export type McpOptions = {
  accounts: AccountCtx[];
  reader?: MediaReader | null;
  now?: () => number;
};

type Content = { type: "text"; text: string } | { type: "image"; data: string; mimeType: string };
type ToolResult = { content: Content[]; isError?: boolean };

const text = (t: string): ToolResult => ({ content: [{ type: "text", text: t }] });
const fail = (t: string): ToolResult => ({ content: [{ type: "text", text: t }], isError: true });

/** `2026-11-13 09:05` in the account's zone. */
function timeIn(tz: string, t: number | null): string {
  if (t == null) return "-";
  return new Date(t + offsetMs(tz, t)).toISOString().slice(0, 16).replace("T", " ");
}

export function chatName(c: Pick<ChatItem, "savedName" | "profileName" | "title" | "waId" | "lid" | "kind">): string {
  return c.savedName ?? c.profileName ?? c.title ?? (c.waId ? `+${c.waId}` : c.lid ? `lid ${c.lid}` : c.kind === "group" ? "Unnamed group" : "Unknown");
}

function chatLine(c: ChatItem, tz: string): string {
  const p = c.lastPreview;
  const preview = p
    ? `${p.direction === "out" ? "me: " : p.senderName && c.kind === "group" ? `${p.senderName}: ` : ""}${p.revoked ? "(deleted)" : (p.body ?? `[${p.voiceNote ? "voice note" : p.type}]`).replace(/\s+/g, " ").slice(0, 120)}`
    : "";
  const flags = [
    c.kind === "group" ? "group" : null,
    c.needsReply ? `waiting since ${timeIn(tz, c.awaitingSince)} (${c.unansweredCount})` : null,
    c.state !== "open" ? c.state + (c.snoozedUntil ? ` until ${timeIn(tz, c.snoozedUntil)}` : "") : null,
  ].filter(Boolean);
  return `- [chat ${c.id}] ${chatName(c)}${c.waId ? ` (+${c.waId})` : ""} · ${timeIn(tz, c.lastMessageAt)}${flags.length ? ` · ${flags.join(" · ")}` : ""}\n  ${preview}`;
}

function messageLine(m: MessageItem, chat: ChatItem, tz: string): string {
  const who = m.direction === "out" ? "me" : (m.senderName ?? (chat.kind === "dm" ? chatName(chat) : (m.senderJid ?? "someone")));
  const media = m.media
    ? ` [${m.media.voiceNote ? "voice note" : m.media.kind}${m.media.filename ? ` "${m.media.filename}"` : ""}, ${m.media.status}${m.media.status === "stored" || m.media.status === "deferred" ? `: get_media message_id=${m.id}` : ""}]`
    : "";
  const body = m.revokedAt ? "(deleted)" : (m.body ?? (m.media ? "" : `[${m.type}]`));
  const extra = [
    m.editedAt ? "edited" : null,
    m.quoted ? `replying to "${(m.quoted.body ?? m.quoted.type ?? "").slice(0, 60)}"` : null,
    m.reactions.length ? m.reactions.map((r) => r.emoji).join("") : null,
  ].filter(Boolean);
  return `[${m.id}] ${timeIn(tz, m.sentAt)} ${who}:${media} ${body}${extra.length ? ` (${extra.join("; ")})` : ""}`;
}

/** Drops rows from the end until the text fits, and says how many were cut. */
export function fitRows<T>(rows: T[], render: (rows: T[], cut: number) => string): string {
  let n = rows.length;
  let out = render(rows, 0);
  while (out.length > MAX_TEXT && n > 1) {
    n = Math.ceil(n / 2);
    out = render(rows.slice(0, n), rows.length - n);
  }
  return out;
}

export function createMcp(opts: McpOptions) {
  const now = opts.now ?? (() => Date.now());
  const byId = new Map(opts.accounts.map((a) => [a.account.id, a]));

  function factory(ctx: McpRequestContext) {
    const principal = ctx.authInfo?.extra?.principal as Principal | undefined;
    const server = new McpServer({ name: "wa-hub", version: "1.0.0" });
    const visible = () => opts.accounts.filter((a) => principal && canRead(principal, a.account.id));
    const accountArg = z.string().min(1).max(32).describe("Account id from list_accounts, e.g. \"vorneo\"");
    /** The account, or a tool error. Unknown and not-allowed read the same. */
    const open = (id: string): AccountCtx | ToolResult => {
      const a = byId.get(id);
      if (!a || !principal || !canRead(principal, id)) {
        return fail(`No account "${id}" for this token. Call list_accounts for the ones it can read.`);
      }
      return a;
    };
    const RO = { readOnlyHint: true, destructiveHint: false, idempotentHint: true, openWorldHint: false } as const;

    server.registerTool(
      "list_accounts",
      {
        title: "List WhatsApp accounts",
        description: "The WhatsApp accounts this token can read, with each one's connection state and how many chats wait for a reply. Start here: every other tool takes one of these ids as `account`.",
        inputSchema: z.strictObject({}),
        annotations: RO,
      },
      async () => {
        const lines: string[] = [];
        for (const a of visible()) {
          const h = await health(a.db, a.account.id, now());
          const c = await counts(a.db, a.account.id, now());
          lines.push(
            `- ${a.account.id} (${a.account.label}): socket ${h.socket}${h.stale ? ", stale" : ""}; ${c.unanswered} waiting for a reply, ${c.snoozed} snoozed, ${c.all} chats; zone ${a.account.policy.timezone}`,
          );
        }
        return text(lines.length ? lines.join("\n") : "This token can't read any account.");
      },
    );

    server.registerTool(
      "list_chats",
      {
        title: "List chats",
        description: `Chats in one account. tab "unanswered" (default) is DMs waiting for a reply, oldest wait first; "all" is every chat, newest first; "snoozed" is chats snoozed into the future. Each line starts with [chat <id>] for get_chat. Use search_messages to find a chat by name, number or words instead.`,
        inputSchema: z.strictObject({
          account: accountArg,
          tab: z.enum(["unanswered", "all", "snoozed"]).default("unanswered"),
          limit: z.number().int().min(1).max(100).default(30).describe("Chats per page, up to 100"),
          cursor: z.string().max(100).optional().describe("next_cursor from the previous page"),
        }),
        annotations: RO,
      },
      async ({ account, tab, limit, cursor }) => {
        const a = open(account);
        if ("content" in a) return a;
        const tz = a.account.policy.timezone;
        const page = await listChats(a.db, a.account.id, { tab, now: now(), limit, cursor: cursor ?? null });
        if (page.chats.length === 0) return text(`No chats in "${tab}".`);
        return text(
          fitRows(page.chats, (rows, cut) =>
            [
              `${rows.length} chats (${tab}, times in ${tz}):`,
              ...rows.map((c) => chatLine(c, tz)),
              cut ? `[cut: ${cut} more chats on this page didn't fit; call again with a smaller limit]` : null,
              page.nextCursor ? `More: call again with cursor="${page.nextCursor}".` : null,
            ]
              .filter(Boolean)
              .join("\n"),
          ),
        );
      },
    );

    server.registerTool(
      "get_chat",
      {
        title: "Read a chat",
        description: `Messages in one chat, oldest first, ending at the newest unless \`before\` (a message id: older page) or \`around\` (a message id from search_messages: the page around it) is given. Each line starts with [<message id>]. Attachments show their status; a stored or deferred one can be opened with get_media. Also lists the chat's notes and external refs.`,
        inputSchema: z.strictObject({
          account: accountArg,
          chat_id: z.number().int().positive().describe("The [chat <id>] from list_chats or search_messages"),
          before: z.number().int().positive().optional().describe("Return messages older than this message id"),
          around: z.number().int().positive().optional().describe("Return the page around this message id"),
          limit: z.number().int().min(1).max(200).default(50).describe("Messages per page, up to 200"),
        }),
        annotations: RO,
      },
      async ({ account, chat_id, before, around, limit }) => {
        const a = open(account);
        if ("content" in a) return a;
        const tz = a.account.policy.timezone;
        const chat = await getChat(a.db, a.account.id, chat_id);
        if (!chat) return fail(`No chat ${chat_id} in ${account}. list_chats or search_messages give valid ids.`);
        const page = await chatMessages(a.db, chat.id, { before: before ?? null, around: around ?? null, limit });
        const notes = (await chatEvents(a.db, chat.id)).filter((e) => e.kind === "note");
        const refs = await externalRefs(a.db, chat.id);
        // Cut from the oldest end: the newest messages are the ones asked for.
        const newestFirst = [...page.messages].reverse();
        return text(
          fitRows(newestFirst, (rows, cut) => {
            const shown = [...rows].reverse();
            return [
              `Chat ${chat.id}: ${chatName(chat)}${chat.waId ? ` (+${chat.waId})` : ""}, ${chat.kind}, state ${chat.state}${chat.needsReply ? `, waiting since ${timeIn(tz, chat.awaitingSince)}` : ""}. Times in ${tz}.`,
              refs.length ? `Refs: ${refs.map((r) => `${r.system}:${r.ref}${r.url ? ` ${r.url}` : ""}`).join(", ")}` : null,
              notes.length ? `Notes:\n${notes.map((n) => `  - ${timeIn(tz, n.createdAt)} ${n.actor}: ${n.body}`).join("\n")}` : null,
              page.hasOlder || cut ? `Older: call again with before=${shown[0]?.id}.` : null,
              ...shown.map((m) => messageLine(m, chat, tz)),
              cut ? `[cut: ${cut} older messages on this page didn't fit in ${MAX_TEXT / 1000} KB]` : null,
              page.hasNewer ? `Newer messages exist: call again without before/around for the latest.` : null,
            ]
              .filter(Boolean)
              .join("\n");
          }),
        );
      },
    );

    server.registerTool(
      "search_messages",
      {
        title: "Search messages",
        description: `Full-text search over one account's messages, plus chats whose name or number matches. Words match as prefixes ("rumah banjar" finds "rumah di Banjarbaru"); a number like 0812... matches +62812.... Hits are newest first, each with its chat id and message id; open one with get_chat around=<message id>.`,
        inputSchema: z.strictObject({
          account: accountArg,
          query: z.string().min(1).max(200),
          limit: z.number().int().min(1).max(50).default(20).describe("Message hits, up to 50"),
        }),
        annotations: RO,
      },
      async ({ account, query, limit }) => {
        const a = open(account);
        if ("content" in a) return a;
        const tz = a.account.policy.timezone;
        const r = await search(a.db, a.account.id, query, limit);
        const mark = (s: string) => s.replace(/\u0002/g, "**").replace(/\u0003/g, "**");
        if (r.chats.length === 0 && r.messages.length === 0) return text(`Nothing matches "${query}".`);
        return text(
          fitRows(r.messages, (rows, cut) =>
            [
              r.chats.length ? `Chats matching "${query}":\n${r.chats.map((c) => chatLine(c, tz)).join("\n")}` : null,
              rows.length ? `Messages (newest first, times in ${tz}):` : null,
              ...rows.map(
                (m) =>
                  `- [chat ${m.chatId}, message ${m.id}] ${timeIn(tz, m.sentAt)} ${m.chat ? chatName(m.chat) : "?"}, ${m.direction === "out" ? "me" : (m.senderName ?? "them")}: ${m.revoked ? "(deleted) " : ""}${mark(m.snippet)}`,
              ),
              cut ? `[cut: ${cut} more hits didn't fit; narrow the query]` : null,
            ]
              .filter(Boolean)
              .join("\n"),
          ),
        );
      },
    );

    server.registerTool(
      "get_media",
      {
        title: "Open an attachment",
        description: `One message's attachment, read for you: an image comes back as an image, a text file as its text, and when a reader is configured, a document as its text and a voice note as a transcript (automatic, may be wrong). On an account that downloads media on demand, the first call asks for the file and says to try again in about a minute.`,
        inputSchema: z.strictObject({
          account: accountArg,
          message_id: z.number().int().positive().describe("The [<message id>] of a message with an attachment, from get_chat"),
        }),
        annotations: { ...RO, idempotentHint: false },
      },
      async ({ account, message_id }) => {
        const a = open(account);
        if ("content" in a) return a;
        const tz = a.account.policy.timezone;
        const row = await a.db.get<Record<string, unknown>>(
          `SELECT m.id, m.chat_id, m.direction, m.sender_name, m.sent_at, md.id AS md_id, md.kind, md.mime, md.bytes, md.filename,
             md.voice_note, md.status, md.object_key
           FROM messages m LEFT JOIN media md ON md.message_id = m.id WHERE m.id = ? AND m.account_id = ?`,
          [message_id, a.account.id],
        );
        if (!row) return fail(`No message ${message_id} in ${account}. get_chat lists message ids.`);
        const chat = await getChat(a.db, a.account.id, Number(row.chat_id));
        const what = row.md_id == null ? "message" : Number(row.voice_note) ? "voice note" : String(row.kind);
        const header = `${row.direction === "out" ? "me" : (row.sender_name ?? (chat ? chatName(chat) : "them"))} in "${chat ? chatName(chat) : "?"}", ${timeIn(tz, Number(row.sent_at))}, ${what}${row.filename ? ` "${row.filename}"` : ""}${row.mime ? `, ${baseMime(String(row.mime))}` : ""}`;
        const say = (body: string) => text(`${header}\n\n${body}`);
        if (row.md_id == null) return say("This message has no attachment.");
        const st = String(row.status);
        if (st === "deferred" || st === "pending" || st === "expired") {
          if (st === "deferred") await requestMedia(a.db, Number(row.md_id));
          return say(`The file isn't downloaded yet (${st === "expired" ? "waiting for the phone to re-upload it" : "asked for it now"}). Try again in about a minute.`);
        }
        if (st !== "stored" || !row.object_key) return say(`The file wasn't kept (status: ${st}), so it can't be opened.`);
        const plan = mediaPlan(row.mime as string | null);
        if (plan === "none") return say("This kind of file can't be read through a tool. Open it in the wa-hub dashboard.");
        const limit = MEDIA_MAX_BYTES[plan];
        if (row.bytes != null && Number(row.bytes) > limit) return say(`The file is too big to read here (limit ${Math.round(limit / 1e6)} MB).`);
        if ((plan === "document" || plan === "audio") && !opts.reader) return say("No reader is configured on this wa-hub, so documents and voice notes can't be read.");
        const language = a.account.policy.transcription;
        if (plan === "audio" && !language) return say(`Transcription is off for ${account}.`);
        if (!a.objects) return fail("The object store is not configured on this wa-hub.");
        const res = await a.objects.get(String(row.object_key));
        if (res.status === 404) return say("The file is missing from storage.");
        if (res.status !== 200) {
          await res.body?.cancel();
          return fail(`Storage answered ${res.status}. Try again later.`);
        }
        const bytes = new Uint8Array(await res.arrayBuffer());
        if (bytes.length > limit) return say(`The file is too big to read here (limit ${Math.round(limit / 1e6)} MB).`);
        const mime = baseMime(String(row.mime));
        if (plan === "image") {
          return { content: [{ type: "text", text: header }, { type: "image", data: Buffer.from(bytes).toString("base64"), mimeType: mime }] };
        }
        if (plan === "text") return say(clipText(new TextDecoder().decode(bytes)) || "(empty file)");
        try {
          if (plan === "document") {
            const md = await opts.reader!.toMarkdown(bytes, mime, String(row.filename ?? `file-${message_id}`));
            const body = md.replace(/\n{3,}/g, "\n\n").trim();
            const hasText = body.split("\n").some((l) => l.trim() && !l.trim().startsWith("#"));
            return say(hasText ? clipText(body) : "The file has no readable text, likely a scan or a photo.");
          }
          const transcript = await opts.reader!.transcribe(bytes, mime, language!);
          return say(transcript ? `Transcript (automatic, may be wrong):\n${clipText(transcript)}` : "No speech to transcribe.");
        } catch (err) {
          return fail(`Reading the file failed: ${(err as Error).message}`);
        }
      },
    );

    server.registerTool(
      "get_stats",
      {
        title: "Account stats",
        description: `Per-day messages in and out, new chats, and median first-response time counted in the account's business hours, for DMs over the last \`days\` days. Also how many chats waited over 2 hours. Days are in the account's time zone.`,
        inputSchema: z.strictObject({
          account: accountArg,
          days: z.number().int().min(1).max(180).default(30),
        }),
        annotations: RO,
      },
      async ({ account, days }) => {
        const a = open(account);
        if ("content" in a) return a;
        const s = await stats(a.db, a.account.id, { days, now: now(), policy: a.account.policy });
        const dur = (ms: number | null) => (ms == null ? "-" : ms < 3_600_000 ? `${Math.round(ms / 60_000)} min` : `${(ms / 3_600_000).toFixed(1)} h`);
        const st = await status(a.db, a.account.id, now());
        return text(
          [
            `${account}, last ${s.days} days (${s.businessHours.tz}, business hours ${s.businessHours.open}:00 to ${s.businessHours.close}:00):`,
            `In ${s.totals.in}, out ${s.totals.out}, new chats ${s.totals.newChats}, median first response ${dur(s.totals.medianResponseMs)} over ${s.totals.responses} replies, ${s.totals.waitingOver2h} waiting over 2 h now.`,
            s.historyPending ? `${s.historyPending} chats are still backfilling history, so "new chats" may be low.` : null,
            `Archive: ${st.totals.chats} chats, ${st.totals.messages} messages; history sync ${st.account.historySync}; media ${st.media.stored} stored, ${st.media.pending} waiting, ${st.media.deferred} on demand.`,
            "day        in  out  new  median",
            ...s.series.filter((d) => d.in || d.out || d.newChats).map((d) => `${d.day} ${String(d.in).padStart(3)} ${String(d.out).padStart(4)} ${String(d.newChats).padStart(4)}  ${dur(d.medianResponseMs)}`),
          ]
            .filter(Boolean)
            .join("\n"),
        );
      },
    );

    return server;
  }

  return createMcpHandler(factory);
}
