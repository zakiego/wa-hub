import { useSyncExternalStore } from "react";

export type Theme = "system" | "light" | "dark";
const KEY = "wa-hub:theme";
const listeners = new Set<() => void>();

function read(): Theme {
  try {
    const v = localStorage.getItem(KEY);
    return v === "light" || v === "dark" ? v : "system";
  } catch {
    return "system";
  }
}

let current: Theme = typeof window === "undefined" ? "system" : read();

/** index.html sets the same attribute before first paint; this keeps it in step afterwards. */
export function setTheme(next: Theme) {
  current = next;
  try {
    if (next === "system") localStorage.removeItem(KEY);
    else localStorage.setItem(KEY, next);
  } catch {
    // Private mode: the choice lasts for this tab.
  }
  const root = document.documentElement;
  if (next === "system") root.removeAttribute("data-theme");
  else root.setAttribute("data-theme", next);
  document.querySelectorAll<HTMLMetaElement>('meta[name="theme-color"]').forEach((m) => {
    const own = m.media.includes("dark") ? CHROME.dark : CHROME.light;
    m.content = next === "system" ? own : CHROME[next];
  });
  listeners.forEach((l) => l());
}

const CHROME = { light: "#ffffff", dark: "#0f1011" };

export function useTheme(): Theme {
  return useSyncExternalStore(
    (l) => {
      listeners.add(l);
      return () => listeners.delete(l);
    },
    () => current,
    () => "system",
  );
}

export const THEMES: Array<{ id: Theme; label: string }> = [
  { id: "system", label: "Ikuti sistem" },
  { id: "light", label: "Terang" },
  { id: "dark", label: "Gelap" },
];
