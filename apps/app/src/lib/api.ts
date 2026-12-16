import { useCallback, useEffect, useReducer, useRef } from "react";

export const API = "/app/api";

export class ApiError extends Error {
  constructor(
    message: string,
    readonly status: number,
    readonly code?: string,
  ) {
    super(message);
  }
}

const MESSAGES: Record<number, string> = {
  401: "Sesi habis. Muat ulang halaman",
  403: "Tidak punya akses ke nomor ini",
  404: "Tidak ditemukan",
  503: "Server belum siap",
};

export type DevData = "demo" | "worst" | "empty" | "parked" | "fresh";
const DEV_MODES: readonly string[] = ["worst", "empty", "parked", "fresh"];

/** break-ui's data switch (dev builds only): `?data=worst`, `empty`, `parked` or `fresh` (no number yet), kept for the tab. */
export function readDevData(): DevData {
  if (!import.meta.env.DEV || import.meta.env.VITEST || typeof window === "undefined") return "demo";
  try {
    const q = new URLSearchParams(location.search).get("data");
    if (q === "demo" || (q && DEV_MODES.includes(q))) sessionStorage.setItem("wa-hub:data", q);
    const v = sessionStorage.getItem("wa-hub:data");
    return v && DEV_MODES.includes(v) ? (v as DevData) : "demo";
  } catch {
    return "demo";
  }
}

export function setDevData(mode: DevData) {
  try {
    sessionStorage.setItem("wa-hub:data", mode);
  } catch {
    // Private mode: the URL below still carries it.
  }
  const url = new URL(location.href);
  url.searchParams.set("data", mode);
  location.assign(url);
}

export async function api<T>(path: string, init?: RequestInit): Promise<T> {
  if (import.meta.env.DEV && readDevData() !== "demo") {
    const { answer } = await import("../dev/fixtures.ts");
    return answer(readDevData(), path, init) as T;
  }
  let res: Response;
  try {
    res = await fetch(API + path, {
      ...init,
      headers: { accept: "application/json", ...(init?.body ? { "content-type": "application/json" } : {}), ...init?.headers },
    });
  } catch {
    throw new ApiError("Server tidak terjangkau", 0);
  }
  if (!res.ok) {
    const body = (await res.json().catch(() => null)) as { error?: string; code?: string } | null;
    throw new ApiError(MESSAGES[res.status] ?? body?.error ?? `Gagal (${res.status})`, res.status, body?.code);
  }
  return (await res.json()) as T;
}

export const post = <T>(path: string, body: unknown) => api<T>(path, { method: "POST", body: JSON.stringify(body) });

export function mediaUrl(account: string, key: string): string {
  return `${API}/accounts/${encodeURIComponent(account)}/media/${key.split("/").map(encodeURIComponent).join("/")}`;
}

export type Resource<T> = {
  data: T | null;
  error: ApiError | null;
  loading: boolean;
  reload: () => Promise<void>;
};

type Entry = { data?: unknown; error?: ApiError; at: number; inflight?: Promise<void> };

// One answer per GET path, shared by every view, so going back to a page paints at once.
const cache = new Map<string, Entry>();
const watchers = new Map<string, Set<() => void>>();

function notify(path: string) {
  watchers.get(path)?.forEach((w) => w());
}

function watch(path: string, w: () => void) {
  let set = watchers.get(path);
  if (!set) watchers.set(path, (set = new Set()));
  set.add(w);
  return () => {
    set.delete(w);
  };
}

export function peek<T>(path: string): T | undefined {
  return cache.get(path)?.data as T | undefined;
}

/** Fetch through the cache (sharing a request already on its way) and return the answer. */
export async function load<T>(path: string): Promise<T> {
  await revalidate(path);
  const e = cache.get(path);
  if (e?.error) throw e.error;
  return e!.data as T;
}

/** Fetch into the cache; a request already on its way is shared, unless `fresh` asks for one sent after a change. */
export function revalidate(path: string, { fresh = false } = {}): Promise<void> {
  const have = cache.get(path);
  if (have?.inflight && !fresh) return have.inflight;
  // Only the latest request may write: an older answer landing after a fresh one would bring back the old list.
  const latest = () => cache.get(path)?.inflight === inflight;
  const inflight: Promise<void> = api<unknown>(path).then(
    (data) => {
      if (!latest()) return;
      cache.set(path, { data, at: Date.now() });
      notify(path);
    },
    (e: unknown) => {
      if (!latest()) return;
      const cur = cache.get(path);
      cache.set(path, { data: cur?.data, error: e as ApiError, at: cur?.at ?? 0 });
      notify(path);
    },
  );
  cache.set(path, { ...have, at: have?.at ?? 0, inflight });
  notify(path);
  return inflight;
}

/** Warm a path a view is about to read (on hover, focus or idle). */
export function prefetch(path: string, maxAge = 15_000) {
  const have = cache.get(path);
  if (have?.inflight || (have?.data !== undefined && Date.now() - have.at < maxAge)) return;
  void revalidate(path);
}

export function clearCache() {
  cache.clear();
}

/**
 * One GET, refetched when the path changes. A cached answer paints at once and refreshes
 * quietly; with nothing cached, the last answer stays on screen while the next loads.
 */
export function useResource<T>(path: string | null, { poll, maxAge = 5_000 }: { poll?: number; maxAge?: number } = {}): Resource<T> {
  const [, rerender] = useReducer((n: number) => n + 1, 0);
  const last = useRef<T | null>(null);

  const entry = path != null ? cache.get(path) : undefined;
  const seen = useRef(entry);
  seen.current = entry;

  useEffect(() => {
    if (path == null) return;
    const stop = watch(path, rerender);
    // An answer (often a hover prefetch) can land between render and this subscription; don't miss it.
    if (cache.get(path) !== seen.current) rerender();
    return stop;
  }, [path]);

  if (entry?.data !== undefined) last.current = entry.data as T;
  const data = (entry?.data as T | undefined) ?? last.current;

  const reload = useCallback(() => (path == null ? Promise.resolve() : revalidate(path)), [path]);

  useEffect(() => {
    if (path == null) return;
    const have = cache.get(path);
    if (!(have?.data !== undefined && Date.now() - have.at < maxAge)) void revalidate(path);
    if (!poll) return;
    const t = setInterval(() => {
      if (document.visibilityState === "visible") void revalidate(path);
    }, poll);
    return () => clearInterval(t);
  }, [path, poll, maxAge]);

  return {
    data,
    error: entry?.error ?? null,
    loading: path != null && (entry?.inflight != null || (entry?.data === undefined && entry?.error == null)),
    reload,
  };
}
