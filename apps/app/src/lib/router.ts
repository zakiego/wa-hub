import { useSyncExternalStore, type MouseEvent } from "react";

export const BASE = "/app/";

export type Route =
  | { view: "home" }
  | { view: "inbox"; account: string; chatId: number | null }
  | { view: "stats"; account: string }
  | { view: "status"; account: string }
  | { view: "connections"; account: string }
  | { view: "numbers"; account: string };

export function parseRoute(pathname: string): Route {
  const rest = pathname.startsWith(BASE) ? pathname.slice(BASE.length) : pathname.replace(/^\/app\/?/, "");
  const [account, view, id] = rest.split("/").filter(Boolean).map(decodeURIComponent);
  if (!account) return { view: "home" };
  if (view === "stats") return { view: "stats", account };
  if (view === "status") return { view: "status", account };
  if (view === "connections") return { view: "connections", account };
  if (view === "numbers") return { view: "numbers", account };
  const chatId = view === "chat" ? Number(id) : NaN;
  return { view: "inbox", account, chatId: Number.isInteger(chatId) && chatId > 0 ? chatId : null };
}

export function href(account: string, path = "", query?: Record<string, string | number | null | undefined>): string {
  const qs = new URLSearchParams();
  for (const [k, v] of Object.entries(query ?? {})) if (v != null && v !== "") qs.set(k, String(v));
  const s = qs.toString();
  return `${BASE}${encodeURIComponent(account)}/${path}${s ? `?${s}` : ""}`;
}

const listeners = new Set<() => void>();
const emit = () => listeners.forEach((l) => l());
if (typeof window !== "undefined") window.addEventListener("popstate", emit);

export function navigate(to: string, { replace = false } = {}) {
  if (to === location.pathname + location.search + location.hash) return;
  if (replace) history.replaceState(null, "", to);
  else history.pushState(null, "", to);
  emit();
}

function subscribe(l: () => void) {
  listeners.add(l);
  return () => listeners.delete(l);
}

const snapshot = () => location.pathname + location.search;

export function useLocation() {
  const path = useSyncExternalStore(subscribe, snapshot, () => BASE);
  const url = new URL(path, "http://x");
  return { route: parseRoute(url.pathname), params: url.searchParams, path };
}

/** For an <a href>: plain clicks stay in the app, modified ones open a tab as usual. */
export function linkClick(e: MouseEvent<HTMLElement>) {
  const a = e.currentTarget.closest("a");
  if (!a || e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey || a.target) return;
  e.preventDefault();
  navigate(a.getAttribute("href") ?? BASE);
}
