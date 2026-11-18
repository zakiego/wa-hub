/**
 * Writes normalized Baileys events into the inbox database. Every entry point
 * records the raw payload first, is idempotent on the WhatsApp message id, and
 * runs one at a time, so a replay of raw_events into a fresh database rebuilds the
 * same inbox.
 *
 * Lumbung holds its single writer for a whole interactive transaction, and every
 * statement is a round trip, so a big history chunk is applied in transactions of
 * at most TX_MESSAGES messages instead of one. A crash between two of them leaves
 * the raw row unprocessed, and replaying it skips what already landed.
 */
import { DEFAULT_POLICY, type Policy } from "../shared/accounts.ts";
import { tx, type Db, type Sql } from "../shared/db.ts";
import { toJson } from "../shared/bufferJson.ts";
import { digitsOf, jidKind, lidJid, pnJid, personJid } from "../shared/jid.ts";
import { mappingOf, normalizeMessage, normalizeUpdate, type ChatRef, type Normalized, type NormalizedMessage } from "./normalize.ts";
import { deriveReplyState } from "./replyState.ts";

type Any = any;

type ChatRow = {
  id: number;
  kind: "dm" | "group";
  jid: string;
  wa_id: string | null;
  lid: string | null;
  title: string | null;
  created_at: number;
  state: "open" | "snoozed" | "done";
  state_at: number | null;
  snoozed_until: number | null;
  needs_reply: number;
};

/** One history request: the chat as the phone names it, and the message to page back from. */
export type BackfillTarget = {
  chatId: number;
  jid: string;
  oldest: { waMessageId: string; fromMe: boolean; sentAt: number };
};

/** One profile photo lookup: the chat, and the JID to ask WhatsApp about. */
export type AvatarTarget = { chatId: number; jid: string };

export type ApplyResult ={ inserted: number; skipped: number; patched: number; media: number[] };

export type EventKind =
  | "messages.upsert"
  | "messaging-history.set"
  | "messages.update"
  | "contacts.upsert"
  | "contacts.update"
  | "chats.upsert"
  | "groups.upsert"
  | "groups.update"
  | "lid-mapping.update";

/** The events the ingest process stores and replays, in the order they arrived. */
export const HANDLED_EVENTS: readonly EventKind[] = [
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

/**
 * Most messages one transaction applies. Lumbung holds its one writer for a whole
 * transaction and each statement is a paced request (db.ts), so a small chunk
 * keeps wa-api's triage writes from waiting behind a history sync.
 */
export const TX_MESSAGES = 10;

const noop = () => undefined;

export class Store {
  readonly db: Db;
  readonly account: string;
  /** What this account keeps: groups, and whether media downloads at once (ADR 0005). */
  readonly policy: Pick<Policy, "groups" | "media">;
  /** Chats changed in the open transaction, refreshed once before it commits. */
  private touched = new Set<number>();
  /** The open transaction, or the db itself between them. Safe because the queue
   *  below never lets two entry points run at once. */
  private q: Sql;
  private queue: Promise<unknown> = Promise.resolve();

  constructor(db: Db, policy: Pick<Policy, "groups" | "media"> = DEFAULT_POLICY) {
    this.db = db;
    this.q = db;
    this.account = db.account;
    this.policy = { groups: policy.groups, media: policy.media };
  }

  /**
   * Baileys fires events without waiting for the last handler, so each entry point
   * queues behind the one before it and they apply in arrival order.
   */
  private serial<T>(fn: () => Promise<T>): Promise<T> {
    const out = this.queue.then(fn, fn);
    this.queue = out.then(noop, noop);
    return out;
  }

  /** Resolves once everything queued so far has run, whether it failed or not. */
  idle(): Promise<void> {
    return this.queue.then(noop, noop);
  }

  /** One write transaction, with the chats it touched derived again before commit. */
  private inTx<T>(fn: () => Promise<T>): Promise<T> {
    return tx(this.db, async (q) => {
      const prev = this.q;
      this.q = q;
      this.touched.clear();
      try {
        const out = await fn();
        for (const id of this.touched) await this.refresh(id);
        return out;
      } finally {
        this.touched.clear();
        this.q = prev;
      }
    });
  }

  /**
   * One Baileys event: stored raw, then applied. A failure to apply leaves the raw
   * row with its error and processed_at null, for `replay` once the bug is fixed.
   */
  ingest(kind: EventKind, payload: Any, now = Date.now()): Promise<ApplyResult> {
    return this.serial(async () => {
      const raw = (await this.db.get<{ id: number }>(
        "INSERT INTO raw_events (kind, received_at, payload) VALUES (?, ?, ?) RETURNING id",
        [kind, now, toJson(payload)],
      ))!;
      try {
        const result = await this.applyNow(kind, payload, now, raw.id);
        await this.db.run("UPDATE raw_events SET processed_at = ? WHERE id = ?", [now, raw.id]);
        return result;
      } catch (err) {
        await this.db
          .run("UPDATE raw_events SET error = ? WHERE id = ?", [String((err as Error)?.stack ?? err), raw.id])
          .catch(noop);
        throw err;
      }
    });
  }

  /** Applies one event without storing it raw. */
  apply(kind: EventKind, payload: Any, now: number, rawEventId: number | null): Promise<ApplyResult> {
    return this.serial(() => this.applyNow(kind, payload, now, rawEventId));
  }

  private async applyNow(kind: EventKind, payload: Any, now: number, rawEventId: number | null): Promise<ApplyResult> {
    const result: ApplyResult = { inserted: 0, skipped: 0, patched: 0, media: [] };
    switch (kind) {
      case "messages.upsert":
        await this.applyMessages(payload.messages ?? [], payload.type === "notify" ? "live" : "history", now, rawEventId, result);
        return result;
      case "messaging-history.set": {
        const messages: Any[] = payload.messages ?? [];
        await this.applyMessages(messages, "history", now, rawEventId, result, {
          first: async () => {
            for (const m of payload.lidPnMappings ?? []) await this.learnFrom(m, now);
            await this.applyContacts(payload.contacts ?? [], now);
            await this.applyChats(payload.chats ?? []);
          },
          // Last, so a crash partway through and a replay count the chunk once.
          last: () => this.historyProgress(payload, messages.length, now),
        });
        return result;
      }
    }
    await this.inTx(async () => {
      switch (kind) {
        case "messages.update":
          for (const u of payload ?? []) await this.applyPatch(normalizeUpdate(u, now), result);
          break;
        case "contacts.upsert":
        case "contacts.update":
          await this.applyContacts(payload ?? [], now);
          break;
        case "chats.upsert":
          await this.applyChats(payload ?? []);
          break;
        case "groups.upsert":
        case "groups.update":
          for (const g of payload ?? []) {
            if (jidKind(g?.id) === "group" && g.subject) await this.setGroupTitle(g.id, g.subject, now);
          }
          break;
        case "lid-mapping.update":
          await this.learnFrom(payload, now);
          break;
      }
    });
    return result;
  }

  /* ------------------------------------------------------------------ messages */

  private async applyMessages(
    messages: Any[],
    mode: "live" | "history",
    now: number,
    rawEventId: number | null,
    result: ApplyResult,
    hooks: { first?: () => Promise<void>; last?: () => Promise<void> } = {},
  ) {
    // History arrives newest first; the reply state is derived per chat anyway, but
    // inserting oldest first keeps pending patches and quotes in a sane order.
    const items = messages
      .map((m) => ({ src: m, n: normalizeMessage(m, now) }))
      .sort((a, b) => sentOf(a.n) - sentOf(b.n));
    const chunks: Array<typeof items> = [];
    for (let i = 0; i < items.length; i += TX_MESSAGES) chunks.push(items.slice(i, i + TX_MESSAGES));
    if (chunks.length === 0) chunks.push([]);

    for (let i = 0; i < chunks.length; i++) {
      await this.inTx(async () => {
        if (i === 0) await hooks.first?.();
        for (const { src, n } of chunks[i]!) {
          if (n.kind === "skip") {
            result.skipped++;
            continue;
          }
          if (n.kind === "message") {
            const inserted = await this.insertMessage(n.message, src, mode, now, rawEventId);
            if (inserted) {
              result.inserted++;
              if (inserted.mediaId) result.media.push(inserted.mediaId);
            } else result.skipped++;
            continue;
          }
          await this.applyPatch(n, result);
        }
        if (i === chunks.length - 1) await hooks.last?.();
      });
    }
  }

  private async insertMessage(m: NormalizedMessage, src: Any, mode: "live" | "history", now: number, rawEventId: number | null) {
    const chatId = await this.resolve(m.chat, now);
    if (chatId == null) return null;
    await this.rememberSender(m, now);
    const origin = mode === "history" ? "history" : m.fromMe ? "phone_app" : "customer";
    const row = await this.q.get<{ id: number }>(
      `INSERT INTO messages (account_id, chat_id, wa_message_id, direction, origin, sender_jid, sender_name, type, body,
         quoted_wa_message_id, reaction_emoji, reaction_to, sent_at, received_at, revoked_at, raw_event_id)
       VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
       ON CONFLICT (account_id, wa_message_id) DO NOTHING
       RETURNING id`,
      [
        this.account,
        chatId,
        m.waMessageId,
        m.fromMe ? "out" : "in",
        origin,
        m.senderJid,
        m.senderName,
        m.type,
        m.body,
        m.quotedWaMessageId,
        m.reactionEmoji,
        m.reactionTo,
        m.sentAt,
        now,
        m.revoked ? m.sentAt : null,
        rawEventId,
      ],
    );

    if (!row) {
      // Seen before. A history stub can still tell us it was revoked since.
      if (m.revoked) {
        await this.q.run("UPDATE messages SET revoked_at = coalesce(revoked_at, ?) WHERE account_id = ? AND wa_message_id = ?", [
          m.sentAt,
          this.account,
          m.waMessageId,
        ]);
      }
      return null;
    }
    this.touched.add(chatId);

    let mediaId: number | null = null;
    if (m.media) {
      // The account's media policy (ADR 0005): `all` queues it now, `on-demand` waits
      // as `deferred` until someone reads it (requestMedia), `none` keeps only the facts.
      const keep = this.policy.media !== "none";
      const status = this.policy.media === "all" ? "pending" : keep ? "deferred" : "placeholder";
      const media = (await this.q.get<{ id: number }>(
        `INSERT INTO media (message_id, kind, mime, bytes, filename, seconds, width, height, voice_note, priority, source, status, error)
         VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING id`,
        [
          row.id,
          m.media.kind,
          m.media.mime,
          m.media.bytes,
          m.media.filename,
          m.media.seconds,
          m.media.width,
          m.media.height,
          m.media.voiceNote ? 1 : 0,
          mode === "live" ? 0 : 1,
          keep ? toJson({ key: src.key, message: src.message, messageTimestamp: src.messageTimestamp }) : null,
          status,
          keep ? null : "not kept: the account's media policy is none",
        ],
      ))!;
      if (status === "pending") mediaId = media.id;
    }

    // Edits or revokes that arrived before their target.
    const patches = await this.q.all<{ id: number; kind: string; body: string | null; at: number }>(
      "SELECT id, kind, body, at FROM pending_patches WHERE account_id = ? AND wa_message_id = ? ORDER BY at",
      [this.account, m.waMessageId],
    );
    for (const p of patches) {
      if (p.kind === "edit") await this.editMessage(m.waMessageId, p.body, p.at);
      else await this.revokeMessage(m.waMessageId, p.at);
      await this.q.run("DELETE FROM pending_patches WHERE id = ?", [p.id]);
    }
    return { id: row.id, mediaId };
  }

  private async applyPatch(n: Normalized, result: ApplyResult) {
    if (n.kind === "skip") {
      result.skipped++;
      return;
    }
    if (n.kind === "message") return;
    const exists = await this.q.get<{ id: number; chat_id: number }>(
      "SELECT id, chat_id FROM messages WHERE account_id = ? AND wa_message_id = ?",
      [this.account, n.targetId],
    );
    if (!exists) {
      const dup = await this.q.get(
        "SELECT 1 FROM pending_patches WHERE account_id = ? AND wa_message_id = ? AND kind = ? AND at = ?",
        [this.account, n.targetId, n.kind, n.at],
      );
      if (!dup) {
        await this.q.run("INSERT INTO pending_patches (account_id, wa_message_id, kind, body, at) VALUES (?, ?, ?, ?, ?)", [
          this.account,
          n.targetId,
          n.kind,
          n.kind === "edit" ? n.body : null,
          n.at,
        ]);
      }
      result.patched++;
      return;
    }
    if (n.kind === "edit") await this.editMessage(n.targetId, n.body, n.at);
    else await this.revokeMessage(n.targetId, n.at);
    this.touched.add(exists.chat_id);
    result.patched++;
  }

  /** The latest text wins; the text before the first edit is kept once. */
  private async editMessage(waMessageId: string, body: string | null, at: number) {
    await this.q.run(
      `UPDATE messages SET
         original_body = CASE WHEN original_body IS NULL AND edited_at IS NULL THEN body ELSE original_body END,
         body = ?, edited_at = ?
       WHERE account_id = ? AND wa_message_id = ? AND (edited_at IS NULL OR edited_at < ?)`,
      [body, at, this.account, waMessageId, at],
    );
  }

  /** Keeps the row and its body; the dashboard shows it marked "ditarik". */
  private async revokeMessage(waMessageId: string, at: number) {
    await this.q.run("UPDATE messages SET revoked_at = coalesce(revoked_at, ?) WHERE account_id = ? AND wa_message_id = ?", [
      at,
      this.account,
      waMessageId,
    ]);
  }

  /* ------------------------------------------------------------------- chats */

  private chatBy(column: "jid" | "wa_id" | "lid", value: string): Promise<ChatRow | undefined> {
    return this.q.get<ChatRow>(`SELECT * FROM chats WHERE account_id = ? AND ${column} = ? ORDER BY id LIMIT 1`, [this.account, value]);
  }

  /** The chat a message belongs to, created on first sight. */
  resolveChat(ref: ChatRef, now: number): Promise<number | null> {
    return this.serial(() => this.inTx(() => this.resolve(ref, now)));
  }

  /** A DM keys on the phone number when known, so a LID chat and a phone chat for
   *  one person end up one row. */
  private async resolve(ref: ChatRef, now: number): Promise<number | null> {
    if (ref.kind === "group") {
      // groups: false drops the chat and every message in it (ADR 0005).
      if (!this.policy.groups) return null;
      const found = await this.chatBy("jid", ref.jid);
      if (found) return found.id;
      const row = (await this.q.get<{ id: number }>(
        "INSERT INTO chats (account_id, kind, jid, created_at) VALUES (?, 'group', ?, ?) RETURNING id",
        [this.account, ref.jid, now],
      ))!;
      return row.id;
    }
    let { pn, lid } = ref;
    if (!pn && !lid) return null;
    if (pn && lid) await this.learn(lid, pn, now);
    if (!pn && lid) pn = await this.pnForLid(lid);
    if (pn && !lid) lid = await this.lidForPn(pn);

    const found = (pn ? await this.chatBy("wa_id", pn) : undefined) ?? (lid ? await this.chatBy("lid", lid) : undefined);
    if (found) {
      if ((pn && !found.wa_id) || (lid && !found.lid)) {
        await this.q.run("UPDATE chats SET wa_id = coalesce(wa_id, ?), lid = coalesce(lid, ?), jid = ? WHERE id = ?", [
          pn,
          lid,
          pn ? pnJid(pn) : found.jid,
          found.id,
        ]);
      }
      return found.id;
    }
    const row = (await this.q.get<{ id: number }>(
      "INSERT INTO chats (account_id, kind, jid, wa_id, lid, created_at) VALUES (?, 'dm', ?, ?, ?, ?) RETURNING id",
      [this.account, pn ? pnJid(pn) : lidJid(lid!), pn, lid, now],
    ))!;
    return row.id;
  }

  private async pnForLid(lid: string): Promise<string | null> {
    const r = await this.q.get<{ pn: string }>("SELECT pn FROM lid_map WHERE lid = ?", [lid]);
    return r?.pn ?? null;
  }

  private async lidForPn(pn: string): Promise<string | null> {
    const r = await this.q.get<{ lid: string }>("SELECT lid FROM lid_map WHERE pn = ? ORDER BY learned_at DESC LIMIT 1", [pn]);
    return r?.lid ?? null;
  }

  private async learnFrom(m: Any, now: number) {
    const pair = mappingOf(m);
    if (pair) await this.learn(pair.lid, pair.pn, now);
  }

  /** A LID <-> phone pair, applied on its own. */
  learnMapping(lid: string, pn: string, now: number): Promise<void> {
    return this.serial(() => this.inTx(() => this.learn(lid, pn, now)));
  }

  /**
   * When the pair arrives after both a LID chat and a phone chat exist for the
   * person, the LID chat folds into the phone chat: its messages and notes move,
   * the newer triage state wins, and the reply state is derived again.
   */
  private async learn(lid: string, pn: string, now: number) {
    const known = await this.pnForLid(lid);
    if (known !== pn) {
      await this.q.run(
        "INSERT INTO lid_map (lid, pn, learned_at) VALUES (?, ?, ?) ON CONFLICT (lid) DO UPDATE SET pn = excluded.pn, learned_at = excluded.learned_at",
        [lid, pn, now],
      );
    }
    const lidChat = await this.q.get<ChatRow>("SELECT * FROM chats WHERE account_id = ? AND kind = 'dm' AND lid = ? AND wa_id IS NULL", [
      this.account,
      lid,
    ]);
    const pnChat = await this.chatBy("wa_id", pn);

    if (lidChat && pnChat && lidChat.id !== pnChat.id) await this.mergeChats(lidChat, pnChat, lid);
    else if (lidChat && !pnChat) {
      await this.q.run("UPDATE chats SET wa_id = ?, jid = ? WHERE id = ?", [pn, pnJid(pn), lidChat.id]);
    } else if (pnChat && !pnChat.lid) {
      await this.q.run("UPDATE chats SET lid = ? WHERE id = ?", [lid, pnChat.id]);
    }

    await this.foldContacts(lid, pn);
  }

  /** One contact row per person: the LID row's names move onto the phone row. */
  private async foldContacts(lid: string, pn: string) {
    const lidRow = await this.q.get("SELECT * FROM contacts WHERE account_id = ? AND jid = ?", [this.account, lidJid(lid)]);
    const pnRow = await this.q.get("SELECT 1 FROM contacts WHERE account_id = ? AND jid = ?", [this.account, pnJid(pn)]);
    if (lidRow && pnRow) {
      await this.q.run(
        `UPDATE contacts SET lid = ?, profile_name = coalesce(profile_name, ?), saved_name = coalesce(saved_name, ?),
           verified_name = coalesce(verified_name, ?), first_seen_at = min(first_seen_at, ?)
         WHERE account_id = ? AND jid = ?`,
        [
          lid,
          lidRow.profile_name as string | null,
          lidRow.saved_name as string | null,
          lidRow.verified_name as string | null,
          lidRow.first_seen_at as number,
          this.account,
          pnJid(pn),
        ],
      );
      await this.q.run("DELETE FROM contacts WHERE account_id = ? AND jid = ?", [this.account, lidJid(lid)]);
    } else if (lidRow) {
      await this.q.run("UPDATE contacts SET jid = ?, wa_id = ? WHERE account_id = ? AND jid = ?", [pnJid(pn), pn, this.account, lidJid(lid)]);
    } else if (pnRow) {
      await this.q.run("UPDATE contacts SET lid = coalesce(lid, ?) WHERE account_id = ? AND jid = ?", [lid, this.account, pnJid(pn)]);
    }
  }

  private async mergeChats(from: ChatRow, into: ChatRow, lid: string) {
    await this.q.run("UPDATE messages SET chat_id = ? WHERE chat_id = ?", [into.id, from.id]);
    await this.q.run("UPDATE chat_events SET chat_id = ? WHERE chat_id = ?", [into.id, from.id]);
    const fromNewer = (from.state_at ?? 0) > (into.state_at ?? 0);
    await this.q.run(
      `UPDATE chats SET lid = ?, created_at = min(created_at, ?), title = coalesce(title, ?),
         state = ?, state_at = ?, snoozed_until = ?,
         avatar_key = coalesce(avatar_key, (SELECT avatar_key FROM chats WHERE id = ?)),
         avatar_at = coalesce(avatar_at, (SELECT avatar_at FROM chats WHERE id = ?))
       WHERE id = ?`,
      [
        lid,
        from.created_at,
        from.title,
        fromNewer ? from.state : into.state,
        fromNewer ? from.state_at : into.state_at,
        fromNewer ? from.snoozed_until : into.snoozed_until,
        from.id,
        from.id,
        into.id,
      ],
    );
    await this.q.run("DELETE FROM chats WHERE id = ?", [from.id]);
    this.touched.delete(from.id);
    this.touched.add(into.id);
  }

  private async applyChats(chats: Any[]) {
    for (const c of chats) {
      const name = c?.name ?? c?.subject;
      if (!name || typeof name !== "string") continue;
      const kind = jidKind(c.id);
      if (kind === "group") await this.setGroupTitle(c.id, name, null);
      else if (kind === "pn" || kind === "lid") {
        const d = digitsOf(c.id);
        if (!d) continue;
        await this.q.run(`UPDATE chats SET title = coalesce(title, ?) WHERE account_id = ? AND ${kind === "pn" ? "wa_id" : "lid"} = ?`, [
          name,
          this.account,
          d,
        ]);
      }
    }
  }

  private async setGroupTitle(jid: string, title: string, now: number | null) {
    if (!this.policy.groups) return;
    const found = await this.chatBy("jid", jid);
    if (found) await this.q.run("UPDATE chats SET title = ? WHERE id = ?", [title, found.id]);
    else if (now != null) {
      await this.q.run("INSERT INTO chats (account_id, kind, jid, title, created_at) VALUES (?, 'group', ?, ?, ?)", [
        this.account,
        jid,
        title,
        now,
      ]);
    }
  }

  /** Derives one chat's summary and reply state again, on its own. */
  refreshChat(chatId: number): Promise<void> {
    return this.serial(() => this.inTx(() => this.refresh(chatId)));
  }

  /**
   * Derives the chat's summary and reply state from its messages. Called once per
   * touched chat at the end of each transaction, so a history chunk costs one pass
   * per chat, not per message.
   */
  private async refresh(chatId: number) {
    const chat = await this.q.get<ChatRow>("SELECT * FROM chats WHERE id = ?", [chatId]);
    if (!chat) return;
    const last = await this.q.get<{ id: number; sent_at: number; direction: string }>(
      "SELECT id, sent_at, direction FROM messages WHERE chat_id = ? AND type != 'reaction' ORDER BY sent_at DESC, id DESC LIMIT 1",
      [chatId],
    );
    const lastIn = (await this.q.get<{ t: number | null }>(
      "SELECT max(sent_at) AS t FROM messages WHERE chat_id = ? AND direction = 'in' AND type NOT IN ('reaction', 'system')",
      [chatId],
    ))!;
    const lastOut = (await this.q.get<{ t: number | null }>(
      "SELECT max(sent_at) AS t FROM messages WHERE chat_id = ? AND direction = 'out' AND type != 'system'",
      [chatId],
    ))!;
    const pending = (await this.q.get<{ first: number | null; last: number | null; n: number }>(
      `SELECT min(sent_at) AS first, max(sent_at) AS last, count(*) AS n FROM messages
       WHERE chat_id = ? AND direction = 'in' AND type NOT IN ('reaction', 'system') AND revoked_at IS NULL AND sent_at > ?`,
      [chatId, lastOut.t ?? -1],
    ))!;

    const reply = deriveReplyState({
      kind: chat.kind,
      state: chat.state,
      stateAt: chat.state_at,
      pending: { first: pending.first, last: pending.last, count: pending.n },
    });
    await this.q.run(
      `UPDATE chats SET last_message_at = ?, last_message_id = ?, last_direction = ?, last_inbound_at = ?,
         last_outbound_at = ?, awaiting_since = ?, needs_reply = ?, unanswered_count = ?, state = ?,
         state_at = CASE WHEN state != ? THEN ? ELSE state_at END
       WHERE id = ?`,
      [
        last?.sent_at ?? null,
        last?.id ?? null,
        last?.direction ?? null,
        lastIn.t,
        lastOut.t,
        reply.awaitingSince,
        reply.needsReply,
        reply.unansweredCount,
        reply.state,
        reply.state,
        pending.last,
        chatId,
      ],
    );
  }

  /* ---------------------------------------------------------------- contacts */

  private async rememberSender(m: NormalizedMessage, now: number) {
    if (m.fromMe) return;
    const { pn, lid } = m.senderIdentity;
    if (pn && lid && m.chat.kind === "group") await this.learn(lid, pn, now);
    if (!pn && !lid) return;
    await this.upsertContact({ pn, lid, profileName: m.senderName }, now);
  }

  private async applyContacts(contacts: Any[], now: number) {
    for (const c of contacts) {
      const ids = [c?.id, c?.lid, c?.phoneNumber];
      let pn: string | null = null;
      let lid: string | null = null;
      for (const j of ids) {
        const pj = personJid(j);
        if (!pj) continue;
        if (jidKind(pj) === "pn") pn ??= digitsOf(pj);
        else lid ??= digitsOf(pj);
      }
      if (!pn && !lid) continue;
      if (pn && lid) await this.learn(lid, pn, now);
      await this.upsertContact(
        { pn, lid, profileName: c.notify ?? null, savedName: c.name ?? null, verifiedName: c.verifiedName ?? null },
        now,
      );
    }
  }

  private async upsertContact(
    c: { pn: string | null; lid: string | null; profileName?: string | null; savedName?: string | null; verifiedName?: string | null },
    now: number,
  ) {
    const pn = c.pn ?? (c.lid ? await this.pnForLid(c.lid) : null);
    const lid = c.lid ?? (pn ? await this.lidForPn(pn) : null);
    const jid = pn ? pnJid(pn) : lidJid(lid!);
    await this.q.run(
      `INSERT INTO contacts (account_id, jid, wa_id, lid, profile_name, saved_name, verified_name, first_seen_at, last_seen_at)
       VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
       ON CONFLICT (account_id, jid) DO UPDATE SET
         wa_id = coalesce(excluded.wa_id, wa_id),
         lid = coalesce(excluded.lid, lid),
         profile_name = coalesce(excluded.profile_name, profile_name),
         saved_name = coalesce(excluded.saved_name, saved_name),
         verified_name = coalesce(excluded.verified_name, verified_name),
         last_seen_at = max(last_seen_at, excluded.last_seen_at)`,
      [this.account, jid, pn, lid, c.profileName ?? null, c.savedName ?? null, c.verifiedName ?? null, now, now],
    );
  }

  /* ---------------------------------------------------------------- backfill */

  /**
   * The next chat to ask the phone about: newest chats first, so the ones people
   * open soonest fill in first. A chat waiting out a retry is skipped until then.
   */
  nextBackfill(now: number): Promise<BackfillTarget | null> {
    return this.serial(async () => {
      for (;;) {
        const chat = await this.db.get<{ id: number; kind: string; jid: string; lid: string | null }>(
          `SELECT id, kind, jid, lid FROM chats
           WHERE account_id = ? AND backfill = 'pending' AND coalesce(backfill_at, 0) <= ?
           ORDER BY last_message_at DESC, id DESC LIMIT 1`,
          [this.account, now],
        );
        if (!chat) return null;
        const oldest = await this.oldestOf(chat.id);
        if (!oldest) {
          // Nothing to anchor a request on: the phone needs a message key.
          await this.db.run("UPDATE chats SET backfill = 'done', backfill_at = ? WHERE id = ?", [now, chat.id]);
          continue;
        }
        // The phone keys most chats on the LID now, so a DM asks under it when known.
        const jid = chat.kind === "dm" && chat.lid ? lidJid(chat.lid) : chat.jid;
        return { chatId: chat.id, jid, oldest };
      }
    });
  }

  /** The oldest message of a chat, the anchor of the next history request. */
  oldestMessage(chatId: number): Promise<BackfillTarget["oldest"] | null> {
    return this.serial(() => this.oldestOf(chatId));
  }

  private async oldestOf(chatId: number): Promise<BackfillTarget["oldest"] | null> {
    const r = await this.db.get<{ wa_message_id: string; direction: string; sent_at: number }>(
      "SELECT wa_message_id, direction, sent_at FROM messages WHERE chat_id = ? ORDER BY sent_at, id LIMIT 1",
      [chatId],
    );
    return r ? { waMessageId: r.wa_message_id, fromMe: r.direction === "out", sentAt: Number(r.sent_at) } : null;
  }

  /**
   * Records one request's outcome. `older`: the page brought older messages, so
   * the chat goes on. `answered` without older: the phone has nothing before it,
   * so the chat is done. No answer: retry after `retryAt`, done after `maxMisses`.
   */
  markBackfill(chatId: number, o: { older: boolean; answered: boolean; now: number; retryAt: number; maxMisses: number }): Promise<void> {
    return this.serial(async () => {
      if (o.older) {
        await this.db.run(
          "UPDATE chats SET backfill_at = ?, backfill_pages = backfill_pages + 1, backfill_misses = 0 WHERE id = ?",
          [o.now, chatId],
        );
      } else if (o.answered) {
        await this.db.run("UPDATE chats SET backfill = 'done', backfill_at = ? WHERE id = ?", [o.now, chatId]);
      } else {
        await this.db.run(
          `UPDATE chats SET backfill_misses = backfill_misses + 1, backfill_at = ?,
             backfill = CASE WHEN backfill_misses + 1 >= ? THEN 'done' ELSE backfill END
           WHERE id = ?`,
          [o.retryAt, o.maxMisses, chatId],
        );
      }
    });
  }

  /** Chats the history backfill could ask about now: pending and not waiting out a retry. */
  backfillDue(now: number): Promise<number> {
    return this.serial(async () => {
      const r = await this.db.get<{ n: number }>(
        "SELECT count(*) AS n FROM chats WHERE account_id = ? AND backfill = 'pending' AND coalesce(backfill_at, 0) <= ?",
        [this.account, now],
      );
      return Number(r?.n ?? 0);
    });
  }

  /* ----------------------------------------------------------------- avatars */

  /**
   * The next chat whose profile photo is due: chats never asked first, then the
   * newest, so the rows people see first fill in first. Only chats with a message,
   * the ones the inbox lists.
   */
  nextAvatar(now: number): Promise<AvatarTarget | null> {
    return this.serial(async () => {
      const chat = await this.db.get<{ id: number; kind: string; jid: string; lid: string | null }>(
        `SELECT id, kind, jid, lid FROM chats
         WHERE account_id = ? AND avatar_next_at <= ? AND last_message_at IS NOT NULL
         ORDER BY avatar_at IS NOT NULL, last_message_at DESC, id DESC LIMIT 1`,
        [this.account, now],
      );
      if (!chat) return null;
      // Asked the way the phone keys the chat, like the backfill: a DM under its LID when known.
      const jid = chat.kind === "dm" && chat.lid ? lidJid(chat.lid) : chat.jid;
      return { chatId: Number(chat.id), jid };
    });
  }

  /** WhatsApp answered: a stored photo's key, or null for no photo (unset or hidden). */
  setAvatar(chatId: number, key: string | null, now: number, nextAt: number): Promise<void> {
    return this.serial(async () => {
      await this.db.run("UPDATE chats SET avatar_key = ?, avatar_at = ?, avatar_next_at = ? WHERE id = ?", [key, now, nextAt, chatId]);
    });
  }

  /** No answer (a timeout, a CDN error): keeps what's stored and asks again at `nextAt`. */
  retryAvatar(chatId: number, nextAt: number): Promise<void> {
    return this.serial(async () => {
      await this.db.run("UPDATE chats SET avatar_next_at = ? WHERE id = ?", [nextAt, chatId]);
    });
  }

  /* ------------------------------------------------------------------ status */

  private async historyProgress(payload: Any, count: number, now: number) {
    const done = payload.isLatest === true || Number(payload.progress) >= 100;
    await this.q.run("UPDATE accounts SET history_messages = history_messages + ?, history_sync = ?, history_sync_at = ? WHERE id = ?", [
      count,
      done ? "done" : "running",
      now,
      this.account,
    ]);
  }

  /** `messaging-history.status` with status complete: the sync is over. */
  historyComplete(now = Date.now()): Promise<void> {
    return this.serial(async () => {
      await this.db.run("UPDATE accounts SET history_sync = 'done', history_sync_at = ? WHERE id = ?", [now, this.account]);
    });
  }

  setMe(meJid: string | null | undefined, meLid: string | null | undefined): Promise<void> {
    return this.serial(async () => {
      await this.db.run("UPDATE accounts SET me_wa_id = coalesce(?, me_wa_id), me_lid = coalesce(?, me_lid) WHERE id = ?", [
        digitsOf(meJid),
        digitsOf(meLid),
        this.account,
      ]);
    });
  }

  /** A socket state change. Written at once, since it's what /health reports. */
  setSocket(socket: string, detail: string | null, now = Date.now()): Promise<void> {
    return this.serial(() =>
      this.inTx(async () => {
        await this.q.run(
          `INSERT INTO health (account_id, socket, socket_at, detail) VALUES (?, ?, ?, ?)
           ON CONFLICT (account_id) DO UPDATE SET socket = excluded.socket, socket_at = excluded.socket_at, detail = excluded.detail`,
          [this.account, socket, now, detail],
        );
        await this.q.run("UPDATE accounts SET status = ?, status_reason = ?, status_at = ? WHERE id = ?", [socket, detail, now, this.account]);
      }),
    );
  }

  heartbeat(now = Date.now()): Promise<void> {
    return this.serial(async () => {
      await this.db.run(
        `INSERT INTO health (account_id, socket, socket_at, heartbeat_at) VALUES (?, 'unknown', ?, ?)
         ON CONFLICT (account_id) DO UPDATE SET heartbeat_at = excluded.heartbeat_at`,
        [this.account, now, now],
      );
    });
  }
}

function sentOf(n: Normalized): number {
  if (n.kind === "message") return n.message.sentAt;
  if (n.kind === "edit" || n.kind === "revoke") return n.at;
  return 0;
}
