import { vi } from "vitest";
import type { Account, Chat, Message, Stats, Status, Thread } from "../lib/types.ts";

export const NOW = Date.parse("2026-11-18T06:00:00Z");

export function account(o: Partial<Account> = {}): Account {
  return {
    id: "vorneo",
    label: "Vorneo",
    policy: { timezone: "Asia/Makassar", media: "all", groups: true },
    scopes: ["read", "triage"],
    health: { ok: true, socket: "open", socketAt: NOW - 3_600_000, stale: false, heartbeatAt: NOW - 60_000, lastEventAt: NOW - 60_000 },
    counts: { unanswered: 1, snoozed: 0, all: 2 },
    ...o,
  };
}

export function chat(o: Partial<Chat> = {}): Chat {
  return {
    id: 1,
    kind: "dm",
    jid: "6280000000201@s.whatsapp.net",
    waId: "6280000000201",
    lid: null,
    title: null,
    savedName: "Bu Rahmah",
    profileName: null,
    lastMessageAt: NOW - 30 * 60_000,
    lastPreview: { type: "text", body: "Rumahnya masih ada?", direction: "in", revoked: false, voiceNote: false, senderName: null, senderJid: null },
    awaitingSince: NOW - 3 * 3_600_000,
    needsReply: true,
    unansweredCount: 2,
    state: "open",
    stateAt: null,
    snoozedUntil: null,
    avatarKey: null,
    ...o,
  };
}

export function message(o: Partial<Message> = {}): Message {
  return {
    id: 10,
    waMessageId: "3EB0A",
    direction: "in",
    origin: "live",
    senderJid: null,
    senderName: null,
    type: "text",
    body: "Rumahnya masih ada?",
    originalBody: null,
    editedAt: null,
    revokedAt: null,
    sentAt: NOW - 30 * 60_000,
    quoted: null,
    media: null,
    reactions: [],
    ...o,
  };
}

export function thread(o: Partial<Thread> = {}): Thread {
  return { chat: chat(), messages: [message()], hasOlder: false, hasNewer: false, events: [], refs: [], now: NOW, ...o };
}

export const stats: Stats = {
  days: 30,
  from: NOW - 29 * 86_400_000,
  businessHours: { open: 8, close: 21, tz: "Asia/Makassar" },
  totals: { in: 12, out: 7, newChats: 3, medianResponseMs: 20 * 60_000, responses: 6, waitingOver2h: 1 },
  historyPending: 0,
  series: [{ day: "2026-11-18", in: 12, out: 7, newChats: 3, medianResponseMs: 20 * 60_000, responses: 6 }],
};

export const status: Status = {
  health: { ok: false, socket: "parked", socketAt: NOW - 600_000, stale: false, heartbeatAt: NOW - 600_000, lastEventAt: NOW - 600_000, detail: "logged out (401)", now: NOW },
  account: { label: "Vorneo", meWaId: "6280000000001", status: "parked", statusReason: "logged out (401)", statusAt: NOW, historySync: "done", historySyncAt: NOW, historyMessages: 2028 },
  totals: { chats: 28, groups: 1, messages: 2062, contacts: 27, rawEvents: 100, rawErrors: 0, pendingPatches: 0, backfillPending: 4, avatarsStored: 17, avatarsNone: 2, avatarsPending: 9, dbBytes: 1_900_000 },
  media: { pending: 1, stored: 11, placeholder: 0, failed: 1, deferred: 3 },
  policy: { timezone: "Asia/Makassar", businessHours: { open: 8, close: 21 }, quietHours: { from: 23, until: 6 }, media: "all", groups: true, transcription: null },
};

type Handler = (url: URL, init: RequestInit | undefined) => unknown;

/** A fetch that answers /app/api routes from a table and records every call. */
export function mockApi(routes: Record<string, Handler>) {
  const calls: Array<{ method: string; path: string; body: unknown }> = [];
  const fetch = vi.fn(async (input: string | URL, init?: RequestInit) => {
    const url = new URL(String(input), "http://localhost");
    const method = init?.method ?? "GET";
    const path = url.pathname.replace(/^\/app\/api/, "");
    calls.push({ method, path: path + url.search, body: init?.body ? JSON.parse(String(init.body)) : undefined });
    const key = Object.keys(routes).find((k) => {
      const [m, p] = k.split(" ");
      return m === method && new RegExp(`^${p}$`).test(path);
    });
    if (!key) return new Response(JSON.stringify({ error: "not found" }), { status: 404 });
    const out = routes[key]!(url, init);
    if (out instanceof Response) return out;
    return new Response(JSON.stringify(out), { status: 200, headers: { "content-type": "application/json" } });
  });
  vi.stubGlobal("fetch", fetch);
  return calls;
}
