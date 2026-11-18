import type { Tab } from "./types.ts";
import { prefetch } from "./api.ts";

export const THREAD_PAGE = 60;
export const STAT_RANGES = [1, 7, 30, 90] as const;
export type StatRange = (typeof STAT_RANGES)[number];

export type ListView = { tab: Tab; sort: string | null; kind: "dm" | "group" | null; late: boolean };

export const chatsPath = (account: string, v: ListView) => {
  const qs = new URLSearchParams({ tab: v.tab, limit: "50" });
  if (v.sort) qs.set("sort", v.sort);
  if (v.kind) qs.set("kind", v.kind);
  if (v.late) qs.set("late", "1");
  return `/accounts/${account}/chats?${qs}`;
};
export const threadPath = (account: string, chatId: number, around?: number | null) =>
  `/accounts/${account}/chats/${chatId}?limit=${THREAD_PAGE}${around ? `&around=${around}` : ""}`;
export const statsPath = (account: string, days: number) => `/accounts/${account}/stats?days=${days}`;
export const statusPath = (account: string) => `/accounts/${account}/status`;

export const loadStats = () => import("../views/stats.tsx");

/** Warm what a page reads before it opens: its data and, for stats, its chart code. */
export function warm(account: string, view: "inbox" | "stats" | "status") {
  if (view === "stats") {
    void loadStats();
    prefetch(statsPath(account, 30));
    prefetch(statsPath(account, 60));
  } else if (view === "status") prefetch(statusPath(account));
  else prefetch(chatsPath(account, { tab: "unanswered", sort: null, kind: null, late: false }));
}
