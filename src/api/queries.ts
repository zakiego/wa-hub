/**
 * The reads behind the inbox API. Each returns plain JSON-ready objects in the
 * shapes apps/vorneo/src/server/waInbox.ts types as WaChatListItem and friends.
 */
import type { Sql } from "../shared/db.ts";

export const STALE_MS = 15 * 60_000;
export const PAGE_SIZE = 100;

type Row = Record<string, unknown>;
const n = (v: unknown) => (v == null ? null : Number(v));
const s = (v: unknown) => (v == null ? null : String(v));

/** Display name columns for a chat, best first: the phone's contact book, a verified
 *  business name, what the person calls themselves, then the chat title. */
const NAME_COLUMNS = `
  (SELECT ct.saved_name FROM contacts ct WHERE ct.account_id = c.account_id
     AND ((c.wa_id IS NOT NULL AND ct.wa_id = c.wa_id) OR (c.lid IS NOT NULL AND ct.lid = c.lid))
     AND ct.saved_name IS NOT NULL LIMIT 1) AS saved_name,
  (SELECT coalesce(ct.verified_name, ct.profile_name) FROM contacts ct WHERE ct.account_id = c.account_id
     AND ((c.wa_id IS NOT NULL AND ct.wa_id = c.wa_id) OR (c.lid IS NOT NULL AND ct.lid = c.lid))
     AND coalesce(ct.verified_name, ct.profile_name) IS NOT NULL LIMIT 1) AS profile_name`;

const CHAT_SELECT = `
  SELECT c.*, ${NAME_COLUMNS},
    lm.type AS lm_type, lm.body AS lm_body, lm.direction AS lm_direction, lm.revoked_at AS lm_revoked_at,
    lm.sender_name AS lm_sender_name, lm.sender_jid AS lm_sender_jid, lmd.voice_note AS lm_voice_note
  FROM chats c
  LEFT JOIN messages lm ON lm.id = c.last_message_id
  LEFT JOIN media lmd ON lmd.message_id = lm.id`;

function chatItem(r: Row) {
  return {
    id: Number(r.id),
    kind: s(r.kind) as "dm" | "group",
    jid: String(r.jid),
    waId: s(r.wa_id),
    lid: s(r.lid),
    title: s(r.title),
    savedName: s(r.saved_name),
    profileName: s(r.profile_name),
    lastMessageAt: n(r.last_message_at),
    lastPreview:
      r.lm_type == null
        ? null
        : {
            type: String(r.lm_type),
            body: s(r.lm_body),
            direction: String(r.lm_direction) as "in" | "out",
            revoked: r.lm_revoked_at != null,
            voiceNote: Number(r.lm_voice_note ?? 0) === 1,
            senderName: s(r.lm_sender_name),
            senderJid: s(r.lm_sender_jid),
          },
    awaitingSince: n(r.awaiting_since),
    needsReply: Number(r.needs_reply) === 1,
    unansweredCount: Number(r.unanswered_count),
    state: String(r.state) as "open" | "snoozed" | "done",
    stateAt: n(r.state_at),
    snoozedUntil: n(r.snoozed_until),
    /** The profile photo in the bucket (avatars/…), served on /v1/media/; null for none yet. */
    avatarKey: s(r.avatar_key),
  };
}
export type ChatItem = ReturnType<typeof chatItem>;

/** What "Belum dibalas" shows: DMs waiting, not done, not snoozed into the future. */
const VISIBLE_UNANSWERED = `c.account_id = ? AND c.kind = 'dm' AND c.needs_reply = 1
  AND (c.state = 'open' OR (c.state = 'snoozed' AND coalesce(c.snoozed_until, 0) <= ?))`;

export async function counts(db: Sql, account: string, now: number) {
  const unanswered = (await db.get(`SELECT count(*) AS n FROM chats c WHERE ${VISIBLE_UNANSWERED}`, [account, now]))!;
  const snoozed = (await db.get("SELECT count(*) AS n FROM chats WHERE account_id = ? AND state = 'snoozed' AND snoozed_until > ?", [
    account,
    now,
  ]))!;
  const all = (await db.get("SELECT count(*) AS n FROM chats WHERE account_id = ? AND last_message_at IS NOT NULL", [account]))!;
  return { unanswered: Number(unanswered.n), snoozed: Number(snoozed.n), all: Number(all.n) };
}

export async function listChats(
  db: Sql,
  account: string,
  opts: { tab: "unanswered" | "all" | "snoozed"; now: number; limit: number; cursor: string | null },
) {
  const limit = Math.min(Math.max(opts.limit, 1), 100);
  let rows: Row[];
  if (opts.tab === "unanswered") {
    // Oldest wait first, as a queue. Offset paging is fine for a queue of tens.
    const offset = Math.max(0, Number(opts.cursor) || 0);
    rows = await db.all(`${CHAT_SELECT} WHERE ${VISIBLE_UNANSWERED} ORDER BY c.awaiting_since ASC, c.id LIMIT ? OFFSET ?`, [
      account,
      opts.now,
      limit + 1,
      offset,
    ]);
    const more = rows.length > limit;
    return { chats: rows.slice(0, limit).map(chatItem), nextCursor: more ? String(offset + limit) : null };
  }
  if (opts.tab === "snoozed") {
    rows = await db.all(
      `${CHAT_SELECT} WHERE c.account_id = ? AND c.state = 'snoozed' AND c.snoozed_until > ? ORDER BY c.snoozed_until LIMIT ?`,
      [account, opts.now, limit],
    );
    return { chats: rows.map(chatItem), nextCursor: null };
  }
  // Newest first, keyset paging on (last_message_at, id).
  const [t, id] = (opts.cursor ?? "").split(":").map(Number);
  const where = t && id ? "AND (c.last_message_at < ? OR (c.last_message_at = ? AND c.id < ?))" : "";
  const params: Array<string | number> = [account, ...(t && id ? [t, t, id] : []), limit + 1];
  rows = await db.all(
    `${CHAT_SELECT} WHERE c.account_id = ? AND c.last_message_at IS NOT NULL ${where}
     ORDER BY c.last_message_at DESC, c.id DESC LIMIT ?`,
    params,
  );
  const more = rows.length > limit;
  const page = rows.slice(0, limit);
  const last = page.at(-1);
  return { chats: page.map(chatItem), nextCursor: more && last ? `${last.last_message_at}:${last.id}` : null };
}

export async function getChat(db: Sql, account: string, id: number) {
  const r = await db.get(`${CHAT_SELECT} WHERE c.account_id = ? AND c.id = ?`, [account, id]);
  return r ? chatItem(r) : null;
}

function messageItem(r: Row) {
  return {
    id: Number(r.id),
    waMessageId: String(r.wa_message_id),
    direction: String(r.direction) as "in" | "out",
    origin: String(r.origin),
    senderJid: s(r.sender_jid),
    senderName: s(r.sender_saved_name) ?? s(r.sender_name),
    type: String(r.type),
    body: s(r.body),
    originalBody: s(r.original_body),
    editedAt: n(r.edited_at),
    revokedAt: n(r.revoked_at),
    sentAt: Number(r.sent_at),
    quoted: null as null | { waMessageId: string; body: string | null; type: string | null; direction: string | null },
    media:
      r.md_id == null
        ? null
        : {
            id: Number(r.md_id),
            kind: String(r.md_kind),
            mime: s(r.md_mime),
            bytes: n(r.md_bytes),
            filename: s(r.md_filename),
            seconds: n(r.md_seconds),
            width: n(r.md_width),
            height: n(r.md_height),
            voiceNote: Number(r.md_voice_note) === 1,
            status: String(r.md_status) as "deferred" | "pending" | "expired" | "stored" | "placeholder" | "failed",
            objectKey: s(r.md_object_key),
          },
    reactions: [] as Array<{ emoji: string; fromMe: boolean; senderName: string | null }>,
  };
}
export type MessageItem = ReturnType<typeof messageItem>;

/**
 * One page of a thread, oldest first, ending just before `before` (a message id),
 * centred on `around` (a search hit deep in a long thread), or at the newest
 * message. Reactions ride on their targets instead of being rows.
 */
export async function chatMessages(
  db: Sql,
  chatId: number,
  opts: { before: number | null; around?: number | null; limit: number },
) {
  const limit = Math.min(Math.max(opts.limit, 1), 200);
  let before = opts.before;
  if (opts.around) {
    const target = await db.get("SELECT sent_at, id FROM messages WHERE id = ? AND chat_id = ?", [opts.around, chatId]);
    if (target) {
      // The message half a page newer than the hit; the page ends just before it.
      const anchor = await db.get(
        `SELECT id FROM messages WHERE chat_id = ? AND type != 'reaction'
           AND (sent_at > ? OR (sent_at = ? AND id > ?))
         ORDER BY sent_at, id LIMIT 1 OFFSET ?`,
        [chatId, Number(target.sent_at), Number(target.sent_at), Number(target.id), Math.floor(limit / 2)],
      );
      before = anchor ? Number(anchor.id) : null;
    }
  }
  const cursor = before ? await db.get("SELECT sent_at, id FROM messages WHERE id = ? AND chat_id = ?", [before, chatId]) : undefined;
  const where = cursor ? "AND (m.sent_at < ? OR (m.sent_at = ? AND m.id < ?))" : "";
  const params: Array<number> = [chatId, ...(cursor ? [Number(cursor.sent_at), Number(cursor.sent_at), Number(cursor.id)] : []), limit + 1];
  const rows = await db.all(
    `SELECT m.*, sc.saved_name AS sender_saved_name,
       md.id AS md_id, md.kind AS md_kind, md.mime AS md_mime, md.bytes AS md_bytes, md.filename AS md_filename,
       md.seconds AS md_seconds, md.width AS md_width, md.height AS md_height, md.voice_note AS md_voice_note,
       md.status AS md_status, md.object_key AS md_object_key
     FROM messages m
     LEFT JOIN contacts sc ON sc.account_id = m.account_id AND sc.jid = m.sender_jid
     LEFT JOIN media md ON md.message_id = m.id
     WHERE m.chat_id = ? AND m.type != 'reaction' ${where}
     ORDER BY m.sent_at DESC, m.id DESC LIMIT ?`,
    params,
  );
  const hasOlder = rows.length > limit;
  // The cursor message itself is newer than the page, so a cursor means more below.
  const hasNewer = !!cursor;
  const page = rows.slice(0, limit).reverse().map(messageItem);
  if (page.length === 0) return { messages: page, hasOlder, hasNewer };

  const ids = page.map((m) => m.waMessageId);
  const marks = ids.map(() => "?").join(",");
  const reactions = await db.all(
    `SELECT reaction_to, reaction_emoji, direction, sender_jid, sender_name, sent_at FROM messages
     WHERE chat_id = ? AND type = 'reaction' AND reaction_to IN (${marks}) ORDER BY sent_at`,
    [chatId, ...ids],
  );
  // Each sender's latest reaction to a message wins; an empty one removes theirs.
  const latest = new Map<string, Map<string, Row>>();
  for (const r of reactions) {
    const target = String(r.reaction_to);
    const who = r.direction === "out" ? "me" : String(r.sender_jid ?? "them");
    if (!latest.has(target)) latest.set(target, new Map());
    latest.get(target)!.set(who, r);
  }
  const byWa = new Map(page.map((m) => [m.waMessageId, m]));
  for (const [target, senders] of latest) {
    const msg = byWa.get(target);
    if (!msg) continue;
    for (const r of senders.values()) {
      if (!r.reaction_emoji) continue;
      msg.reactions.push({ emoji: String(r.reaction_emoji), fromMe: r.direction === "out", senderName: s(r.sender_name) });
    }
  }

  const quoteRows = rows.filter((r) => r.quoted_wa_message_id != null);
  if (quoteRows.length) {
    const qids = [...new Set(quoteRows.map((r) => String(r.quoted_wa_message_id)))];
    const found = await db.all(
      `SELECT wa_message_id, body, type, direction FROM messages WHERE chat_id = ? AND wa_message_id IN (${qids.map(() => "?").join(",")})`,
      [chatId, ...qids],
    );
    const qmap = new Map(found.map((q) => [String(q.wa_message_id), q]));
    for (const r of quoteRows) {
      const msg = page.find((m) => m.id === Number(r.id));
      const q = qmap.get(String(r.quoted_wa_message_id));
      if (msg) {
        msg.quoted = {
          waMessageId: String(r.quoted_wa_message_id),
          body: q ? s(q.body) : null,
          type: q ? s(q.type) : null,
          direction: q ? s(q.direction) : null,
        };
      }
    }
  }
  return { messages: page, hasOlder, hasNewer };
}

export async function chatEvents(db: Sql, chatId: number) {
  return (await db.all("SELECT id, kind, body, actor, created_at FROM chat_events WHERE chat_id = ? ORDER BY created_at, id", [chatId])).map((r) => ({ id: Number(r.id), kind: String(r.kind), body: s(r.body), actor: String(r.actor), createdAt: Number(r.created_at) }));
}

/** Turns what a person typed into a safe FTS5 query: every word quoted, the last
 *  one as a prefix, so "rumah banjar" finds "rumah di Banjarbaru". */
export function ftsQuery(q: string): string | null {
  const words = q
    .normalize("NFKC")
    .split(/[\s\p{P}]+/u)
    .map((w) => w.trim())
    .filter(Boolean)
    .slice(0, 8);
  if (words.length === 0) return null;
  return words.map((w, i) => `"${w.replace(/"/g, '""')}"${i === words.length - 1 ? "*" : ""}`).join(" ");
}

/** Snippet marks: control characters the dashboard turns into <mark>, so nothing in
 *  a message can be mistaken for markup. */
export const MARK_START = "\u0002";
export const MARK_END = "\u0003";

export async function search(db: Sql, account: string, q: string, limit = 50) {
  const fts = ftsQuery(q);
  // People type "0812-..." while numbers are stored as "62812...".
  const typed = q.replace(/\D/g, "");
  const digits = typed.startsWith("0") ? `62${typed.slice(1)}` : typed;
  const like = `%${q.trim().replace(/[%_]/g, "")}%`;
  const chats =
    q.trim().length < 2
      ? []
      : (
          await db.all(
            `${CHAT_SELECT} WHERE c.account_id = ? AND (
               (? != '' AND (c.wa_id LIKE ? OR c.lid LIKE ?)) OR c.title LIKE ? OR EXISTS (
                 SELECT 1 FROM contacts ct WHERE ct.account_id = c.account_id
                   AND ((c.wa_id IS NOT NULL AND ct.wa_id = c.wa_id) OR (c.lid IS NOT NULL AND ct.lid = c.lid))
                   AND (ct.saved_name LIKE ? OR ct.profile_name LIKE ?)))
             ORDER BY c.last_message_at DESC LIMIT 10`,
            [account, digits.length >= 4 ? digits : "", `%${digits}%`, `%${digits}%`, like, like, like],
          )
        ).map(chatItem);
  if (!fts) return { chats, messages: [] };
  const rows = await db.all(
    `SELECT m.id, m.chat_id, m.direction, m.type, m.sent_at, m.sender_name, m.revoked_at,
       snippet(messages_fts, 0, ?, ?, '…', 14) AS snippet
     FROM messages_fts f JOIN messages m ON m.id = f.rowid
     WHERE messages_fts MATCH ? AND m.account_id = ?
     ORDER BY m.sent_at DESC LIMIT ?`,
    [MARK_START, MARK_END, fts, account, Math.min(limit, 100)],
  );
  const chatIds = [...new Set(rows.map((r) => Number(r.chat_id)))];
  const chatMap = new Map<number, ChatItem | null>();
  for (const id of chatIds) chatMap.set(id, await getChat(db, account, id));
  return {
    chats,
    messages: rows.map((r) => ({
      id: Number(r.id),
      chatId: Number(r.chat_id),
      chat: chatMap.get(Number(r.chat_id)) ?? null,
      direction: String(r.direction),
      type: String(r.type),
      sentAt: Number(r.sent_at),
      senderName: s(r.sender_name),
      revoked: r.revoked_at != null,
      snippet: String(r.snippet ?? ""),
    })),
  };
}

export async function health(db: Sql, account: string, now: number) {
  const h = await db.get("SELECT socket, socket_at, heartbeat_at, detail FROM health WHERE account_id = ?", [account]);
  const last = (await db.get("SELECT max(received_at) AS t FROM raw_events"))!;
  const pulse = Math.max(Number(h?.heartbeat_at ?? 0), Number(h?.socket_at ?? 0)) || null;
  const stale = pulse == null || now - pulse > STALE_MS;
  const socket = s(h?.socket) ?? "unknown";
  return {
    ok: socket === "open" && !stale,
    socket,
    socketAt: n(h?.socket_at),
    detail: s(h?.detail),
    heartbeatAt: n(h?.heartbeat_at),
    lastEventAt: n(last.t),
    stale,
    now,
  };
}

export async function status(db: Sql, account: string, now: number) {
  const acct = (await db.get("SELECT * FROM accounts WHERE id = ?", [account]))!;
  const mediaRows = await db.all("SELECT status, count(*) AS n FROM media GROUP BY status");
  const media = Object.fromEntries(mediaRows.map((r) => [String(r.status), Number(r.n)]));
  const one = async (sql: string) => Number((await db.get(sql))!.n);
  const size = (await db.get("SELECT page_count * page_size AS n FROM pragma_page_count(), pragma_page_size()"))!;
  return {
    health: await health(db, account, now),
    account: {
      label: String(acct.label),
      meWaId: s(acct.me_wa_id),
      status: String(acct.status),
      statusReason: s(acct.status_reason),
      statusAt: n(acct.status_at),
      historySync: String(acct.history_sync),
      historySyncAt: n(acct.history_sync_at),
      historyMessages: Number(acct.history_messages),
    },
    totals: {
      chats: await one("SELECT count(*) AS n FROM chats"),
      groups: await one("SELECT count(*) AS n FROM chats WHERE kind = 'group'"),
      messages: await one("SELECT count(*) AS n FROM messages"),
      contacts: await one("SELECT count(*) AS n FROM contacts"),
      rawEvents: await one("SELECT count(*) AS n FROM raw_events"),
      rawErrors: await one("SELECT count(*) AS n FROM raw_events WHERE processed_at IS NULL"),
      pendingPatches: await one("SELECT count(*) AS n FROM pending_patches"),
      backfillPending: await one("SELECT count(*) AS n FROM chats WHERE backfill = 'pending'"),
      // Profile photos (avatars.ts): stored, known to be hidden or unset, never asked yet.
      avatarsStored: await one("SELECT count(*) AS n FROM chats WHERE avatar_key IS NOT NULL"),
      avatarsNone: await one("SELECT count(*) AS n FROM chats WHERE avatar_key IS NULL AND avatar_at IS NOT NULL"),
      avatarsPending: await one("SELECT count(*) AS n FROM chats WHERE avatar_at IS NULL AND last_message_at IS NOT NULL"),
      dbBytes: Number(size.n),
    },
    media: {
      // Waiting for the phone to re-upload (reupload.ts) is still waiting.
      pending: (media.pending ?? 0) + (media.expired ?? 0),
      stored: media.stored ?? 0,
      placeholder: media.placeholder ?? 0,
      failed: media.failed ?? 0,
      // Kept for on-demand download (ADR 0005), fetched when first opened.
      deferred: media.deferred ?? 0,
    },
  };
}

/** A client's own references on a chat (ADR 0006). */
export async function externalRefs(db: Sql, chatId: number) {
  return (
    await db.all("SELECT id, system, ref, url, actor, created_at FROM external_refs WHERE chat_id = ? ORDER BY created_at, id", [chatId])
  ).map((r) => ({ id: Number(r.id), system: String(r.system), ref: String(r.ref), url: s(r.url), actor: String(r.actor), createdAt: Number(r.created_at) }));
}
