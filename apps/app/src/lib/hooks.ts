import type { ResizableController } from "@ui-sdk/react/resizable";
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, useSyncExternalStore } from "react";

/** True while the media query matches; follows resizes. */
export function useMediaQuery(query: string): boolean {
  const subscribe = useCallback(
    (onChange: () => void) => {
      const mq = window.matchMedia(query);
      mq.addEventListener?.("change", onChange);
      return () => mq.removeEventListener?.("change", onChange);
    },
    [query],
  );
  return useSyncExternalStore(subscribe, () => window.matchMedia(query).matches, () => false);
}

/** A callback ref and the element's width in pixels; follows resizes. 0 until it's measured. */
export function useWidth<T extends HTMLElement>(): [(el: T | null) => void, number] {
  const [el, setEl] = useState<T | null>(null);
  const [width, setWidth] = useState(0);
  useLayoutEffect(() => {
    if (!el) return;
    setWidth(el.clientWidth);
    const ro = new ResizeObserver(() => setWidth(el.clientWidth));
    ro.observe(el);
    return () => ro.disconnect();
  }, [el]);
  return [setEl, width];
}

/**
 * Keeps the first panel of a resizable group at a fixed width in pixels as the group grows or shrinks (a bigger window, the sidebar
 * collapsing), the way Linear does. On its own, ui-sdk keeps each panel's share instead. Call the returned function from
 * `onLayoutCommit`, so a drag sets the new width to keep.
 */
export function useFixedWidth(controller: ResizableController, id: string, enabled: boolean) {
  const px = useRef<number | null>(null);
  const remember = useCallback(
    (layout: number[]) => {
      const width = groupOf(id)?.clientWidth ?? 0;
      if (width > 0 && !controller.isCollapsed(id)) px.current = (layout[0]! / 100) * width;
    },
    [controller, id],
  );
  useEffect(() => {
    const el = groupOf(id);
    if (!enabled || !el) return;
    remember(controller.getLayout());
    const ro = new ResizeObserver(() => {
      if (px.current == null || controller.isCollapsed(id) || el.hasAttribute("data-dragging") || el.clientWidth === 0) return;
      controller.resize(id, `${Math.round(px.current)}px`);
    });
    ro.observe(el);
    return () => ro.disconnect();
  }, [controller, id, enabled, remember]);
  return useMemo(() => ({ remember, width: () => px.current }), [remember]);
}

const groupOf = (panelId: string) => document.getElementById(panelId)?.parentElement ?? null;

/** A yes/no preference kept in localStorage, like whether the info panel stays open. */
export function useStoredFlag(key: string, fallback: boolean): [boolean, (next: boolean) => void] {
  const [value, setValue] = useState(() => {
    try {
      const v = localStorage.getItem(key);
      return v == null ? fallback : v === "1";
    } catch {
      return fallback;
    }
  });
  const set = useCallback(
    (next: boolean) => {
      setValue(next);
      try {
        localStorage.setItem(key, next ? "1" : "0");
      } catch {
        // Private mode: the choice lasts for this page only.
      }
    },
    [key],
  );
  return [value, set];
}
