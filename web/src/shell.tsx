import { Button as BaseButton } from "@ui-sdk/react/button";
import { Menu, MenuGroupLabel, MenuItemIndicator, MenuRadioGroup, MenuRadioItem, MenuTrigger } from "@ui-sdk/react/menu";
import { Select, SelectContent, SelectItem, SelectLabel, SelectTrigger, SelectValue } from "@ui-sdk/react/select";
import { CaretUpDownIcon, ChartLineUpIcon, CheckIcon, DesktopIcon, MagnifyingGlassIcon, MoonIcon, PulseIcon, SunIcon, TrayIcon } from "@phosphor-icons/react";
import { clsx } from "clsx";
import { lazy, Suspense, useEffect, useMemo, useState, type ReactNode } from "react";
import { compact, num } from "./lib/format.ts";
import { warm } from "./lib/paths.ts";
import { href, linkClick, navigate, type Route } from "./lib/router.ts";
import { setTheme, THEMES, useTheme, type Theme } from "./lib/theme.ts";
import type { Account } from "./lib/types.ts";
import { buttonClass, IconButton } from "./ui/button.tsx";
import { Dot, Toasts } from "./ui/misc.tsx";
import { ShellContext } from "./ui/page.tsx";
import { MenuPopup, Panel } from "./ui/popups.tsx";

const Palette = lazy(() => import("./components/palette.tsx").then((m) => ({ default: m.Palette })));

export const healthTone = (a: Account) => (a.health.ok ? "ok" : a.health.socket === "parked" || a.health.error ? "bad" : "warn");

export const PAGES = [
  { view: "inbox", path: "", label: "Inbox", key: "i", icon: <TrayIcon /> },
  { view: "stats", path: "stats", label: "Statistik", key: "s", icon: <ChartLineUpIcon /> },
  { view: "status", path: "status", label: "Status", key: "t", icon: <PulseIcon /> },
] as const;

function Monogram({ label }: { label: string }) {
  return (
    <span aria-hidden="true" className="flex size-5 shrink-0 items-center justify-center rounded-[5px] bg-strong text-[11px] font-semibold text-canvas">
      {label.slice(0, 1).toUpperCase()}
    </span>
  );
}

function AccountSwitcher({ accounts, current, route }: { accounts: Account[]; current: Account; route: Route }) {
  const go = (id: string | null) => {
    if (!id || id === current.id) return;
    const view = route.view === "stats" ? "stats" : route.view === "status" ? "status" : "";
    navigate(href(id, view));
  };
  return (
    <Select value={current.id} onValueChange={(v) => go(v as string | null)} items={accounts.map((a) => ({ value: a.id, label: a.label }))}>
      <SelectLabel className="sr-only">Akun</SelectLabel>
      <SelectTrigger className="flex h-8 min-w-0 flex-1 cursor-default items-center gap-2 rounded-md px-1.5 text-left outline-none hover:bg-tint focus-visible:outline-2 focus-visible:outline-brand data-open:bg-tint">
        <Monogram label={current.label} />
        <span className="min-w-0 truncate text-[13px] font-[590] text-strong">
          <SelectValue />
        </span>
        <CaretUpDownIcon aria-hidden="true" className="size-3 shrink-0 text-subtle" />
      </SelectTrigger>
      <SelectContent
        sideOffset={6}
        className="popup switcher z-50 w-60 rounded-lg bg-control p-1 shadow-[0_0_0_1px_var(--line),var(--shadow-lg)] outline-none"
      >
        {accounts.map((a) => (
          <SelectItem
            key={a.id}
            value={a.id}
            label={a.label}
            className="flex h-8 cursor-default items-center gap-2 rounded-md px-2 text-[13px] outline-none data-highlighted:bg-tint"
          >
            <Monogram label={a.label} />
            <span className="min-w-0 flex-1 truncate">{a.label}</span>
            {a.counts && a.counts.unanswered > 0 && <span className="text-xs text-subtle tabular-nums">{compact(a.counts.unanswered)}</span>}
            <Dot tone={healthTone(a)} />
            <CheckIcon aria-hidden="true" className={clsx("size-3.5 shrink-0", a.id === current.id ? "text-text" : "invisible")} />
          </SelectItem>
        ))}
      </SelectContent>
    </Select>
  );
}

function NavLink({ account, page, active, count, onNavigate }: { account: string; page: (typeof PAGES)[number]; active: boolean; count?: number; onNavigate?: () => void }) {
  return (
    <BaseButton
      render={<a href={href(account, page.path)} aria-current={active ? "page" : undefined} />}
      onPointerEnter={() => warm(account, page.view)}
      onFocus={() => warm(account, page.view)}
      onClick={(e) => {
        linkClick(e);
        onNavigate?.();
      }}
      className={clsx(
        "group flex h-[30px] cursor-default items-center gap-2 rounded-md px-2 text-[13px] font-[510] outline-none focus-visible:outline-2 focus-visible:outline-brand",
        active ? "bg-recessed text-strong" : "text-label hover:bg-tint hover:text-text",
        "[&_svg]:size-4 [&_svg]:shrink-0",
      )}
    >
      <span className={active ? "text-text" : "text-subtle"}>{page.icon}</span>
      <span className="flex-1">{page.label}</span>
      {count != null && count > 0 && (
        <span aria-hidden="true" className="text-xs text-subtle tabular-nums">
          {num(count)}
        </span>
      )}
    </BaseButton>
  );
}

const THEME_ICON: Record<Theme, ReactNode> = { system: <DesktopIcon />, light: <SunIcon />, dark: <MoonIcon /> };

function ThemeMenu() {
  const theme = useTheme();
  return (
    <Menu>
      <MenuTrigger aria-label="Tema" className={buttonClass("ghost", "md", "w-8 px-0")}>
        {THEME_ICON[theme]}
      </MenuTrigger>
      <MenuPopup side="top" align="start" className="w-44">
        <MenuRadioGroup value={theme} onValueChange={(v) => setTheme(v as Theme)}>
          <MenuGroupLabel className="px-2 pt-1 pb-1.5 text-xs font-medium text-subtle">Tema</MenuGroupLabel>
          {THEMES.map((t) => (
            <MenuRadioItem
              key={t.id}
              value={t.id}
              closeOnSelect
              className="flex h-8 cursor-default items-center gap-2 rounded-md px-2 text-[13px] outline-none data-highlighted:bg-tint [&_svg]:size-4"
            >
              <span className="text-subtle">{THEME_ICON[t.id]}</span>
              <span className="flex-1">{t.label}</span>
              <MenuItemIndicator>
                <CheckIcon className="size-3.5" />
              </MenuItemIndicator>
            </MenuRadioItem>
          ))}
        </MenuRadioGroup>
      </MenuPopup>
    </Menu>
  );
}

const HEALTH: Record<string, string> = { ok: "Tersambung", warn: "Menyambung", bad: "Terputus" };

function Sidebar({ accounts, current, route, onNavigate, onSearch }: { accounts: Account[]; current: Account; route: Route; onNavigate?: () => void; onSearch: () => void }) {
  const tone = healthTone(current);
  return (
    <div className="flex h-full flex-col gap-2 px-2.5 py-2">
      <div className="flex h-9 items-center gap-1">
        <AccountSwitcher accounts={accounts} current={current} route={route} />
        <IconButton aria-label="Cari atau lompat" onClick={onSearch}>
          <MagnifyingGlassIcon />
        </IconButton>
      </div>
      <nav aria-label="Menu" className="flex flex-col gap-px">
        {PAGES.map((p) => (
          <NavLink key={p.view} account={current.id} page={p} active={route.view === p.view} count={p.view === "inbox" ? current.counts?.unanswered : undefined} onNavigate={onNavigate} />
        ))}
      </nav>
      <div className="mt-auto flex items-center gap-1">
        <BaseButton
          render={<a href={href(current.id, "status")} />}
          onClick={(e) => {
            linkClick(e);
            onNavigate?.();
          }}
          className="flex h-8 min-w-0 flex-1 cursor-default items-center gap-2 rounded-md px-2 text-xs text-subtle outline-none hover:text-text focus-visible:outline-2 focus-visible:outline-brand"
        >
          <Dot tone={tone} />
          <span className="truncate">{HEALTH[tone]}</span>
        </BaseButton>
        <ThemeMenu />
      </div>
    </div>
  );
}

const typing = (t: EventTarget | null) => t instanceof HTMLElement && !!t.closest("input, textarea, select, [contenteditable='true']");

/** The app frame: a sidebar on the page, and the view in an inset panel beside it (a drawer below lg). */
export function Shell({ accounts, current, route, children }: { accounts: Account[]; current: Account; route: Route; children: ReactNode }) {
  const [menu, setMenu] = useState(false);
  const [palette, setPalette] = useState(false);
  const shell = useMemo(() => ({ openMenu: () => setMenu(true), openPalette: () => setPalette(true) }), []);

  // ⌘K opens the palette; G then I, S or T jumps between pages, as in Linear.
  useEffect(() => {
    let leader = 0;
    const onKey = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && !e.altKey && e.key.toLowerCase() === "k") {
        e.preventDefault();
        setPalette((o) => !o);
        return;
      }
      if (e.defaultPrevented || e.metaKey || e.ctrlKey || e.altKey || typing(e.target)) return;
      const key = e.key.toLowerCase();
      if (key === "g") {
        leader = Date.now();
        return;
      }
      const page = Date.now() - leader < 1200 ? PAGES.find((p) => p.key === key) : undefined;
      leader = 0;
      if (page) {
        e.preventDefault();
        navigate(href(current.id, page.path));
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [current.id]);

  return (
    <ShellContext.Provider value={shell}>
      <div className="flex h-dvh overflow-hidden bg-canvas">
        <aside className="hidden w-[232px] shrink-0 lg:block">
          <Sidebar accounts={accounts} current={current} route={route} onSearch={() => setPalette(true)} />
        </aside>
        <Panel open={menu} onOpenChange={setMenu} side="left" title="Menu" className="bg-canvas!">
          <Sidebar
            accounts={accounts}
            current={current}
            route={route}
            onNavigate={() => setMenu(false)}
            onSearch={() => {
              setMenu(false);
              setPalette(true);
            }}
          />
        </Panel>
        <div className="flex min-w-0 flex-1 flex-col lg:py-2 lg:pr-2">
          <main className="flex min-h-0 flex-1 flex-col overflow-hidden bg-surface lg:rounded-[10px] lg:shadow-[0_0_0_1px_var(--line),var(--shadow-xs)]">{children}</main>
        </div>
        <Toasts />
        {palette && (
          <Suspense>
            <Palette open={palette} onOpenChange={setPalette} accounts={accounts} current={current} />
          </Suspense>
        )}
      </div>
    </ShellContext.Provider>
  );
}
