/**
 * Stats: per local day, messages in and out, new chats, and first-response time
 * counted in business hours. Day, zone and hours come from the account's policy
 * (ADR 0005); the defaults are vorneo's, 08:00 to 21:00 WITA. Computed from the
 * messages table on request: a few thousand rows a month is nothing for SQLite.
 *
 * A chat counts as new on the day of its first message. That's known when the
 * first message stored arrived live (the chat began while ingest was running), or
 * once the backfill (ingest/backfill.ts) is done with the chat, which also covers
 * one it gave up on after unanswered requests: then it's a best guess. A chat
 * known only from history whose backfill isn't done may have older messages, so
 * it's left out of "new" and counted in `historyPending`, for the range's chats.
 * The one per-message read pages through, since Lumbung caps the rows a single
 * statement returns and half a year of messages can pass that.
 */
import { DEFAULT_POLICY, type Policy } from "../shared/accounts.ts";
import type { Sql } from "../shared/db.ts";
import { offsetMs } from "../shared/tz.ts";

export const WITA_MS = 8 * 3_600_000;
export const OPEN_HOUR = DEFAULT_POLICY.businessHours.open;
export const CLOSE_HOUR = DEFAULT_POLICY.businessHours.close;
type Hours = { open: number; close: number };
const DAY_MS = 86_400_000;
const PAGE_ROWS = 5_000;

/** `YYYY-MM-DD` of a moment, at a zone offset (WITA by default). */
export function witaDay(t: number, offset = WITA_MS): string {
  return new Date(t + offset).toISOString().slice(0, 10);
}

/** Milliseconds between two moments that fall inside business hours. */
export function businessMs(start: number, end: number, hours: Hours = DEFAULT_POLICY.businessHours, offset = WITA_MS): number {
  if (end <= start) return 0;
  let total = 0;
  // Walk local days; a reply weeks later is still a handful of iterations.
  let dayStart = Math.floor((start + offset) / DAY_MS) * DAY_MS - offset;
  while (dayStart < end) {
    const open = dayStart + hours.open * 3_600_000;
    const close = dayStart + hours.close * 3_600_000;
    total += Math.max(0, Math.min(end, close) - Math.max(start, open));
    dayStart += DAY_MS;
  }
  return total;
}

export function median(xs: number[]): number | null {
  if (xs.length === 0) return null;
  const sorted = [...xs].sort((a, b) => a - b);
  const mid = Math.floor(sorted.length / 2);
  return sorted.length % 2 ? sorted[mid]! : Math.round((sorted[mid - 1]! + sorted[mid]!) / 2);
}

type Msg = { id?: number; chat_id: number; direction: string; type: string; revoked_at: number | null; sent_at: number };

/**
 * First-response gaps: for each burst of customer messages, from its first message
 * to the next reply. Bursts that never got a reply are left out of the median and
 * counted apart.
 */
export function responseGaps(messages: Msg[]): Array<{ start: number; end: number }> {
  const gaps: Array<{ start: number; end: number }> = [];
  let chat = -1;
  let waiting: number | null = null;
  for (const m of messages) {
    if (m.chat_id !== chat) {
      chat = m.chat_id;
      waiting = null;
    }
    if (m.direction === "in") {
      if (m.type === "reaction" || m.type === "system" || m.revoked_at != null) continue;
      waiting ??= m.sent_at;
    } else if (m.type !== "system" && waiting != null) {
      gaps.push({ start: waiting, end: m.sent_at });
      waiting = null;
    }
  }
  return gaps;
}

export async function stats(
  db: Sql,
  account: string,
  opts: { days: number; now: number; policy?: Pick<Policy, "timezone" | "businessHours"> },
) {
  const policy = opts.policy ?? DEFAULT_POLICY;
  const hours = policy.businessHours;
  // The offset in force now, used for the whole range: exact for zones without
  // daylight saving (every Indonesian one), an hour off at a DST change otherwise.
  const off = offsetMs(policy.timezone, opts.now);
  const localDay = (t: number) => witaDay(t, off);
  const days = Math.min(Math.max(Math.floor(opts.days), 1), 180);
  const todayStart = Math.floor((opts.now + off) / DAY_MS) * DAY_MS - off;
  const from = todayStart - (days - 1) * DAY_MS;

  const perDay = new Map<string, { day: string; in: number; out: number; newChats: number; responses: number[] }>();
  for (let t = from; t <= todayStart; t += DAY_MS) {
    const day = localDay(t);
    perDay.set(day, { day, in: 0, out: 0, newChats: 0, responses: [] });
  }

  const counts = await db.all<{ day: string; direction: string; n: number }>(
    `SELECT date((m.sent_at + ${off}) / 1000, 'unixepoch') AS day, m.direction, count(*) AS n
     FROM messages m JOIN chats c ON c.id = m.chat_id
     WHERE m.account_id = ? AND c.kind = 'dm' AND m.sent_at >= ? AND m.type NOT IN ('reaction', 'system')
     GROUP BY day, m.direction`,
    [account, from],
  );
  for (const r of counts) {
    const d = perDay.get(r.day);
    if (!d) continue;
    if (r.direction === "in") d.in = Number(r.n);
    else d.out = Number(r.n);
  }

  const firsts = await db.all<{ day: string; n: number }>(
    // SQLite takes the bare `origin` from the row min() picked, the first message's,
    // only while min() is the query's one aggregate.
    `SELECT date((first + ${off}) / 1000, 'unixepoch') AS day, count(*) AS n FROM (
       SELECT min(m.sent_at) AS first, m.origin AS origin, c.backfill AS backfill
       FROM messages m JOIN chats c ON c.id = m.chat_id
       WHERE m.account_id = ? AND c.kind = 'dm' GROUP BY m.chat_id
     ) WHERE first >= ? AND (backfill = 'done' OR origin != 'history') GROUP BY day`,
    [account, from],
  );
  for (const r of firsts) {
    const d = perDay.get(r.day);
    if (d) d.newChats = Number(r.n);
  }

  // A week of lead-in so a burst that started before the window still pairs up.
  // Keyset pages on (chat_id, sent_at, id), the order responseGaps needs.
  const msgs: Msg[] = [];
  for (let after: Msg | null = null; ; ) {
    const page: Msg[] = await db.all<Msg>(
      `SELECT m.id, m.chat_id, m.direction, m.type, m.revoked_at, m.sent_at FROM messages m JOIN chats c ON c.id = m.chat_id
       WHERE m.account_id = ? AND c.kind = 'dm' AND m.sent_at >= ?
         ${after ? "AND (m.chat_id, m.sent_at, m.id) > (?, ?, ?)" : ""}
       ORDER BY m.chat_id, m.sent_at, m.id LIMIT ?`,
      [account, from - 7 * DAY_MS, ...(after ? [after.chat_id, after.sent_at, after.id!] : []), PAGE_ROWS],
    );
    msgs.push(...page);
    if (page.length < PAGE_ROWS) break;
    after = page.at(-1)!;
  }
  const all: number[] = [];
  for (const g of responseGaps(msgs)) {
    if (g.start < from) continue;
    const ms = businessMs(g.start, g.end, hours, off);
    all.push(ms);
    perDay.get(localDay(g.start))?.responses.push(ms);
  }

  const waiting = (await db.get<{ n: number }>(
    `SELECT count(*) AS n FROM chats WHERE account_id = ? AND kind = 'dm' AND needs_reply = 1
       AND (state = 'open' OR (state = 'snoozed' AND coalesce(snoozed_until, 0) <= ?)) AND awaiting_since < ?`,
    [account, opts.now, opts.now - 2 * 3_600_000],
  ))!;

  const pending = (await db.get<{ n: number }>(
    `SELECT count(*) AS n FROM (
       SELECT min(m.sent_at) AS first, m.origin AS origin, c.last_message_at AS last
       FROM messages m JOIN chats c ON c.id = m.chat_id
       WHERE m.account_id = ? AND c.kind = 'dm' AND c.backfill != 'done' GROUP BY m.chat_id
     ) WHERE last >= ? AND origin = 'history'`,
    [account, from],
  ))!;

  const series = [...perDay.values()].map((d) => ({
    day: d.day,
    in: d.in,
    out: d.out,
    newChats: d.newChats,
    medianResponseMs: median(d.responses),
    responses: d.responses.length,
  }));
  return {
    days,
    from,
    businessHours: { open: hours.open, close: hours.close, tz: policy.timezone },
    totals: {
      in: series.reduce((a, d) => a + d.in, 0),
      out: series.reduce((a, d) => a + d.out, 0),
      newChats: series.reduce((a, d) => a + d.newChats, 0),
      medianResponseMs: median(all),
      responses: all.length,
      waitingOver2h: Number(waiting.n),
    },
    historyPending: Number(pending.n),
    series,
  };
}
