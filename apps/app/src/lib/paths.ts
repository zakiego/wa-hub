import type { Tab } from "./types.ts";
import { prefetch } from "./api.ts";

export const THREAD_PAGE = 60;
export const STAT_RANGES = [1, 7, 30, 90] as const;
export type StatRange = (typeof STAT_RANGES)[number];

export type ListView = { tab: Tab; sort: string | null; kind: "dm" | "group" | null; late: boolean };

/** Each tab's order when the URL names none: the newest first. The API's own default for unanswered is the longest wait. */
export const DEFAULT_SORT: Partial<Record<Tab, string>> = { unanswered: "newest", all: "recent" };

export const chatsPath = (account: string, v: ListView) => {
  const qs = new URLSearchParams({ tab: v.tab, limit: "50" });
  const sort = v.sort ?? DEFAULT_SORT[v.tab];
  if (sort) qs.set("sort", sort);
  if (v.kind) qs.set("kind", v.kind);
  if (v.late) qs.set("late", "1");
  return `/accounts/${account}/chats?${qs}`;
};
export const threadPath = (account: string, chatId: number, around?: number | null) =>
  `/accounts/${account}/chats/${chatId}?limit=${THREAD_PAGE}${around ? `&around=${around}` : ""}`;
export const statsPath = (account: string, days: number) => `/accounts/${account}/stats?days=${days}`;
export const statusPath = (account: string) => `/accounts/${account}/status`;
export const pairPath = (account: string) => `/accounts/${account}/pair`;

// Each page is its own chunk. Loading one twice returns the same promise.
export const loadInbox = () => import("../views/inbox.tsx");
export const loadThread = () => import("../components/thread.tsx");
export const loadStats = () => import("../views/stats.tsx");
export const loadStatus = () => import("../views/status.tsx");
export const loadConnections = () => import("../views/connections.tsx");
export const loadNumbers = () => import("../views/numbers.tsx");

/** Start a page's code without waiting for it, e.g. alongside the first API request. */
export function warmCode(view: "inbox" | "stats" | "status" | "connections" | "numbers" | "chat") {
  const load = { inbox: loadInbox, stats: loadStats, status: loadStatus, connections: loadConnections, numbers: loadNumbers, chat: loadThread }[view];
  void load().catch(() => {});
}

/** Warm what a page reads before it opens: its code and its data. */
export function warm(account: string, view: "inbox" | "stats" | "status" | "connections" | "numbers") {
  warmCode(view);
  if (view === "stats") {
    prefetch(statsPath(account, 30));
    prefetch(statsPath(account, 60));
  } else if (view === "status") prefetch(statusPath(account));
  else if (view === "connections") prefetch("/connections");
  else if (view === "numbers") prefetch("/accounts");
  else prefetch(chatsPath(account, { tab: "all", sort: null, kind: null, late: false }));
}
