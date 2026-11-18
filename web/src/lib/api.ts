import { useCallback, useEffect, useRef, useState } from "react";

export const API = "/app/api";

export class ApiError extends Error {
  constructor(
    message: string,
    readonly status: number,
  ) {
    super(message);
  }
}

const MESSAGES: Record<number, string> = {
  401: "Sesi habis. Muat ulang halaman",
  403: "Tidak punya akses ke akun ini",
  404: "Tidak ditemukan",
  503: "Server belum siap",
};

/** break-ui's data switch (dev builds only): `?data=worst` or `?data=empty`, kept for the tab. */
export function readDevData(): "demo" | "worst" | "empty" {
  if (!import.meta.env.DEV || import.meta.env.VITEST || typeof window === "undefined") return "demo";
  try {
    const q = new URLSearchParams(location.search).get("data");
    if (q === "worst" || q === "empty" || q === "demo") sessionStorage.setItem("wa-hub:data", q);
    const v = sessionStorage.getItem("wa-hub:data");
    return v === "worst" || v === "empty" ? v : "demo";
  } catch {
    return "demo";
  }
}

export function setDevData(mode: "demo" | "worst" | "empty") {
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
    const body = (await res.json().catch(() => null)) as { error?: string } | null;
    throw new ApiError(MESSAGES[res.status] ?? body?.error ?? `Gagal (${res.status})`, res.status);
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
  set: (next: T | ((prev: T | null) => T)) => void;
};

/** One GET, refetched when the path changes; the last answer stays on screen while the next loads. */
export function useResource<T>(path: string | null, { poll }: { poll?: number } = {}): Resource<T> {
  const [data, setData] = useState<T | null>(null);
  const [error, setError] = useState<ApiError | null>(null);
  const [loading, setLoading] = useState(path != null);
  const current = useRef(path);
  current.current = path;

  const load = useCallback(async () => {
    if (path == null) return;
    setLoading(true);
    try {
      const next = await api<T>(path);
      if (current.current !== path) return;
      setData(next);
      setError(null);
    } catch (e) {
      if (current.current !== path) return;
      setError(e as ApiError);
    } finally {
      if (current.current === path) setLoading(false);
    }
  }, [path]);

  useEffect(() => {
    void load();
    if (!poll) return;
    const t = setInterval(() => {
      if (document.visibilityState === "visible") void load();
    }, poll);
    return () => clearInterval(t);
  }, [load, poll]);

  const set = useCallback((next: T | ((prev: T | null) => T)) => {
    setData((prev) => (typeof next === "function" ? (next as (p: T | null) => T)(prev) : next));
  }, []);

  return { data, error, loading, reload: load, set };
}
