import { Button as BaseButton } from "@ui-sdk/react/button";
import { Menu, MenuGroupLabel, MenuItemIndicator, MenuRadioGroup, MenuRadioItem, MenuTrigger } from "@ui-sdk/react/menu";
import { SegmentedControl, SegmentedControlIndicator, SegmentedControlItem } from "@ui-sdk/react/segmented-control";
import { createResizableController, Resizable, ResizableHandle, ResizablePanel } from "@ui-sdk/react/resizable";
import { CaretUpDownIcon, ChartLineUpIcon, CheckIcon, DesktopIcon, DeviceMobileIcon, GearSixIcon, MagnifyingGlassIcon, MoonIcon, PlugsConnectedIcon, PlusIcon, PulseIcon, SidebarSimpleIcon, SunIcon, TrayIcon } from "@phosphor-icons/react";
import { clsx } from "clsx";
import { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { compact, num } from "./lib/format.ts";
import { healthOf, healthTone } from "./lib/health.ts";
import { useFixedWidth, useMediaQuery } from "./lib/hooks.ts";
import { warm } from "./lib/paths.ts";
import { href, linkClick, navigate, type Route } from "./lib/router.ts";
import { setTheme, THEMES, useTheme, type Theme } from "./lib/theme.ts";
import type { Account } from "./lib/types.ts";
import { buttonClass, IconButton } from "./ui/button.tsx";
import { Dot, Toasts } from "./ui/misc.tsx";
import { Kbd, Monogram, ShellContext } from "./ui/page.tsx";
import { MenuLine, MenuPopup, MenuRow, Sheet, Tip } from "./ui/popups.tsx";

const Palette = lazy(() => import("./components/palette.tsx").then((m) => ({ default: m.Palette })));
const AddNumberDialog = lazy(() => import("./components/add-number.tsx").then((m) => ({ default: m.AddNumberDialog })));

export { healthTone } from "./lib/health.ts";

export const PAGES = [
  { view: "inbox", path: "", label: "Inbox", key: "i", group: "number", icon: <TrayIcon />, Icon: TrayIcon },
  { view: "stats", path: "stats", label: "Statistik", key: "s", group: "number", icon: <ChartLineUpIcon />, Icon: ChartLineUpIcon },
  { view: "status", path: "status", label: "Status", key: "t", group: "number", icon: <PulseIcon />, Icon: PulseIcon },
  { view: "numbers", path: "numbers", label: "Nomor", key: "n", group: "settings", icon: <DeviceMobileIcon />, Icon: DeviceMobileIcon },
  { view: "connections", path: "connections", label: "Koneksi", key: "c", group: "settings", icon: <PlugsConnectedIcon />, Icon: PlugsConnectedIcon },
] as const;

/** The page to stay on when the account changes. A chat belongs to its account, so the inbox opens on its list. */
const pagePath = (route: Route) => (route.view === "home" || route.view === "inbox" ? "" : route.view);

function AccountSwitcher({ accounts, current, route, collapsed, onAdd }: { accounts: Account[]; current: Account; route: Route; collapsed?: boolean; onAdd: () => void }) {
  const { tone, label } = healthOf(current);
  return (
    <Menu>
      <MenuTrigger
        aria-label={`Nomor: ${current.label}, ${label}`}
        className={clsx(
          "group flex min-w-0 cursor-default items-center gap-2.5 rounded-xl text-left outline-none hover:bg-tint focus-visible:outline-2 focus-visible:outline-brand data-open:bg-tint",
          collapsed ? "size-10 shrink-0 justify-center" : "h-14 w-full shrink-0 px-2",
        )}
      >
        <span className="relative">
          <Monogram label={current.label} size={collapsed ? 28 : 32} />
          <span className="absolute -right-0.5 -bottom-0.5 flex rounded-full ring-2 ring-canvas">
            <Dot tone={tone} />
          </span>
        </span>
        {!collapsed && (
          <span className="flex min-w-0 flex-1 flex-col">
            <span className="truncate text-base leading-5 font-semibold text-strong">{current.label}</span>
            <span className="truncate text-sm leading-[18px] text-subtle">{label}</span>
          </span>
        )}
        {!collapsed && <CaretUpDownIcon aria-hidden="true" className="size-4 shrink-0 text-subtle" />}
      </MenuTrigger>
      <MenuPopup side="bottom" align="start" className="switcher w-64">
        <MenuRadioGroup value={current.id} onValueChange={(v) => v !== current.id && navigate(href(v as string, pagePath(route)))}>
          <MenuGroupLabel className="px-2 pt-1 pb-1.5 text-xs font-medium text-subtle">Nomor</MenuGroupLabel>
          {accounts.map((a) => (
            <MenuRadioItem
              key={a.id}
              value={a.id}
              closeOnSelect
              className="flex h-9 cursor-default items-center gap-2.5 rounded-lg px-2 text-sm outline-none data-highlighted:bg-tint"
            >
              <span className="relative">
                <Monogram label={a.label} size={24} />
                <span className="absolute -right-0.5 -bottom-0.5 flex rounded-full ring-2 ring-control">
                  <Dot tone={healthTone(a)} />
                </span>
              </span>
              <span className="min-w-0 flex-1 truncate">{a.label}</span>
              {a.counts && a.counts.unanswered > 0 && <span className="text-xs text-subtle tabular-nums">{compact(a.counts.unanswered)}</span>}
              <MenuItemIndicator>
                <CheckIcon aria-hidden="true" className="size-3.5 text-strong" />
              </MenuItemIndicator>
            </MenuRadioItem>
          ))}
        </MenuRadioGroup>
        <MenuLine />
        <MenuRow onClick={onAdd}>
          <PlusIcon />
          Tambah nomor
        </MenuRow>
        <MenuRow onClick={() => navigate(href(current.id, "numbers"))}>
          <GearSixIcon />
          Kelola nomor
        </MenuRow>
      </MenuPopup>
    </Menu>
  );
}

function NavLink({
  account,
  page,
  active,
  count,
  collapsed,
  onNavigate,
}: {
  account: string;
  page: (typeof PAGES)[number];
  active: boolean;
  count?: number;
  collapsed?: boolean;
  onNavigate?: () => void;
}) {
  const link = (
    <BaseButton
      render={<a href={href(account, page.path)} aria-current={active ? "page" : undefined} aria-description={count ? `${num(count)} belum dibalas` : undefined} />}
      onPointerEnter={() => warm(account, page.view)}
      onFocus={() => warm(account, page.view)}
      onClick={(e) => {
        linkClick(e);
        onNavigate?.();
      }}
      className={clsx(
        "group relative flex h-9 cursor-default items-center gap-3 rounded-lg px-3 text-base font-medium outline-none focus-visible:outline-2 focus-visible:outline-brand",
        active ? "bg-base text-strong shadow-[0_0_0_1px_var(--line),var(--shadow-xs)]" : "text-label hover:bg-tint hover:text-text",
        collapsed && "w-10 justify-center px-0",
        "[&_svg]:size-[18px] [&_svg]:shrink-0",
      )}
    >
      <span className={active ? "text-text" : "text-subtle"}>{page.icon}</span>
      <span className={collapsed ? "sr-only" : "flex-1 whitespace-nowrap"}>{page.label}</span>
      {count != null && count > 0 &&
        (collapsed ? (
          <span aria-hidden="true" className="absolute top-1.5 right-1.5 size-2 rounded-full bg-send" />
        ) : (
          <span aria-hidden="true" className="flex h-5 min-w-5 items-center justify-center rounded-full bg-send px-1.5 text-xs font-semibold text-on-send tabular-nums">
            {num(count)}
          </span>
        ))}
    </BaseButton>
  );
  // Always wrapped, so toggling the sidebar never remounts the link under focus; the tip only opens in the rail.
  return (
    <Tip side="right" disabled={!collapsed} label={<KeyHint label={page.label} keys={["G", page.key.toUpperCase()]} />}>
      {link}
    </Tip>
  );
}

function KeyHint({ label, keys }: { label: string; keys: string[] }) {
  return (
    <span className="flex items-center gap-2">
      {label}
      <span className="flex gap-0.5">
        {keys.map((k) => (
          <Kbd key={k}>{k}</Kbd>
        ))}
      </span>
    </span>
  );
}

/** The sidebar's icon buttons: a step up from the app's 32px, to sit with its 36px rows. */
const RAIL_BUTTON = "h-9! w-9! [&_svg]:size-[18px]!";

const THEME_ICON: Record<Theme, ReactNode> = { system: <DesktopIcon />, light: <SunIcon />, dark: <MoonIcon /> };

function ThemeMenu() {
  const theme = useTheme();
  return (
    <Menu>
      <MenuTrigger aria-label="Tema" className={buttonClass("ghost", "md", clsx("rounded-lg px-0", RAIL_BUTTON))}>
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
              className="flex h-8 cursor-default items-center gap-2 rounded-md px-2 text-sm outline-none data-highlighted:bg-tint [&_svg]:size-4"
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


function Sidebar({
  accounts,
  current,
  route,
  collapsed = false,
  onToggle,
  onNavigate,
  onSearch,
  onAdd,
}: {
  accounts: Account[];
  current: Account;
  route: Route;
  collapsed?: boolean;
  onToggle?: () => void;
  onNavigate?: () => void;
  onSearch: () => void;
  onAdd: () => void;
}) {
  const search = (
    <Tip side={collapsed ? "right" : "bottom"} label={<KeyHint label="Cari atau lompat" keys={[MOD, "K"]} />}>
      <IconButton aria-label="Cari atau lompat" aria-keyshortcuts="Meta+K Control+K" onClick={onSearch} className={RAIL_BUTTON}>
        <MagnifyingGlassIcon />
      </IconButton>
    </Tip>
  );
  const toggle = onToggle && (
    <Tip side={collapsed ? "right" : "top"} label={<KeyHint label={collapsed ? "Buka sidebar" : "Ciutkan sidebar"} keys={["["]} />}>
      <IconButton aria-label={collapsed ? "Buka sidebar" : "Ciutkan sidebar"} aria-keyshortcuts="[" onClick={onToggle} className={RAIL_BUTTON}>
        <SidebarSimpleIcon />
      </IconButton>
    </Tip>
  );
  const nav = (group: "number" | "settings") =>
    PAGES.filter((p) => p.group === group).map((p) => (
      <NavLink
        key={p.view}
        account={current.id}
        page={p}
        active={route.view === p.view}
        count={p.view === "inbox" ? current.counts?.unanswered : undefined}
        collapsed={collapsed}
        onNavigate={onNavigate}
      />
    ));
  return (
    <div className={clsx("flex h-full flex-col gap-3 py-3", collapsed ? "items-center px-0" : "px-3")}>
      <AccountSwitcher accounts={accounts} current={current} route={route} collapsed={collapsed} onAdd={onAdd} />
      {collapsed ? (
        search
      ) : (
        <BaseButton
          aria-label="Cari atau lompat"
          aria-keyshortcuts="Meta+K Control+K"
          onClick={onSearch}
          className="flex h-9 cursor-default items-center gap-3 rounded-lg bg-base px-3 text-base text-subtle shadow-[0_0_0_1px_var(--line),var(--shadow-xs)] outline-none hover:text-subtle focus-visible:outline-2 focus-visible:outline-brand"
        >
          <MagnifyingGlassIcon aria-hidden="true" className="size-[18px] shrink-0" />
          <span className="flex-1 text-left">Cari</span>
          <span aria-hidden="true" className="flex gap-0.5">
            <Kbd>{MOD}</Kbd>
            <Kbd>K</Kbd>
          </span>
        </BaseButton>
      )}
      <nav aria-label="Menu" className={clsx("flex flex-col gap-1", collapsed && "items-center")}>
        {nav("number")}
        {collapsed ? <span aria-hidden="true" className="my-2.5 h-px w-6 bg-line" /> : <span className="px-3 pt-5 pb-1.5 text-sm font-medium text-subtle">Pengaturan</span>}
        {nav("settings")}
      </nav>
      <div className={clsx("mt-auto flex items-center gap-1", collapsed && "flex-col")}>
        {collapsed ? (
          <Tip side="right" label="Tambah nomor">
            <IconButton aria-label="Tambah nomor" onClick={onAdd} className={RAIL_BUTTON}>
              <PlusIcon />
            </IconButton>
          </Tip>
        ) : (
          <BaseButton
            onClick={onAdd}
            className="flex h-9 min-w-0 flex-1 cursor-default items-center gap-3 rounded-lg px-3 text-base font-medium text-label outline-none hover:bg-tint hover:text-text focus-visible:outline-2 focus-visible:outline-brand"
          >
            <PlusIcon aria-hidden="true" className="size-[18px] shrink-0 text-subtle" />
            <span className="truncate">Tambah nomor</span>
          </BaseButton>
        )}
        <ThemeMenu />
        {toggle}
      </div>
    </div>
  );
}

/** The pages on a phone or tablet: one tap away at the bottom, where a thumb rests. Hidden while a chat fills a phone screen. */
function BottomNav({ current, route, hidden }: { current: Account; route: Route; hidden: boolean }) {
  const tone = healthTone(current);
  const unanswered = current.counts?.unanswered ?? 0;
  return (
    <nav
      aria-label="Halaman"
      // Only one set of page links is on screen at a time, so agents see one "Status", not two.
      data-agent-hidden={hidden || undefined}
      className={clsx(
        "grid shrink-0 grid-cols-5 border-t border-hairline bg-surface pb-[env(safe-area-inset-bottom)] lg:hidden",
        route.view === "inbox" && route.chatId != null && "max-md:hidden",
      )}
    >
      {PAGES.map((p) => {
        const active = route.view === p.view;
        // The badge and dot are read as a description, so the link's name stays the page's name.
        const note = p.view === "inbox" && unanswered > 0 ? `${compact(unanswered)} belum dibalas` : p.view === "status" && tone !== "ok" ? healthOf(current).label : undefined;
        return (
          <BaseButton
            key={p.view}
            render={<a href={href(current.id, p.path)} aria-current={active ? "page" : undefined} aria-description={note} />}
            onPointerDown={() => warm(current.id, p.view)}
            onClick={linkClick}
            className={clsx(
              "flex h-[54px] cursor-default flex-col items-center justify-center gap-1 text-2xs leading-none font-[510] outline-none focus-visible:outline-2 focus-visible:-outline-offset-4 focus-visible:outline-brand",
              active ? "text-strong" : "text-subtle",
            )}
          >
            <span className="relative">
              <p.Icon aria-hidden="true" weight={active ? "fill" : "regular"} className="size-6" />
              {p.view === "inbox" && unanswered > 0 && (
                <>
                  {/* A dot, not a number: the inbox opens on Semua, and the count lives on the Belum dibalas tab. */}
                  <span aria-hidden="true" className="absolute -top-0.5 -right-0.5 size-2 rounded-full bg-send ring-2 ring-surface" />
                </>
              )}
              {p.view === "status" && tone !== "ok" && (
                <>
                  <span aria-hidden="true" className="absolute -top-0.5 -right-0.5 flex rounded-full ring-2 ring-surface">
                    <Dot tone={tone} />
                  </span>
                </>
              )}
            </span>
            {p.label}
          </BaseButton>
        );
      })}
    </nav>
  );
}

const THEME_SHORT: Record<Theme, string> = { system: "Sistem", light: "Terang", dark: "Gelap" };

/** Accounts and theme on a phone or tablet, where the sidebar that holds them is gone. */
function AccountSheet({
  open,
  onOpenChange,
  accounts,
  current,
  route,
  onAdd,
}: {
  open: boolean;
  onOpenChange: (o: boolean) => void;
  accounts: Account[];
  current: Account;
  route: Route;
  onAdd: () => void;
}) {
  const theme = useTheme();
  const view = pagePath(route);
  return (
    <Sheet open={open} onOpenChange={onOpenChange} title="Nomor">
      <ul className="flex flex-col gap-1 px-2">
        {accounts.map((a) => {
          const active = a.id === current.id;
          return (
            <li key={a.id}>
              <BaseButton
                render={<a href={href(a.id, view)} aria-current={active ? "page" : undefined} />}
                onClick={(e) => {
                  linkClick(e);
                  onOpenChange(false);
                }}
                className={clsx(
                  "flex min-h-13 cursor-default items-center gap-3 rounded-xl px-3 outline-none active:bg-tint focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-brand",
                  active && "bg-tint",
                )}
              >
                <Monogram label={a.label} size={28} />
                <span className="flex min-w-0 flex-1 flex-col">
                  <span className="line-clamp-2 text-lg leading-5 font-[510] break-words text-strong">{a.label}</span>
                  <span className="flex items-center gap-1.5 text-sm leading-[18px] text-subtle">
                    <Dot tone={healthTone(a)} />
                    {healthOf(a).label}
                    {a.counts && a.counts.unanswered > 0 && <span className="tabular-nums"> · {compact(a.counts.unanswered)} belum dibalas</span>}
                  </span>
                </span>
                <CheckIcon aria-hidden="true" weight="bold" className={clsx("size-4 shrink-0 text-strong", !active && "invisible")} />
              </BaseButton>
            </li>
          );
        })}
        <li>
          <BaseButton
            onClick={() => {
              onOpenChange(false);
              onAdd();
            }}
            className="flex min-h-13 w-full cursor-default items-center gap-3 rounded-xl px-3 text-left outline-none active:bg-tint focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-brand"
          >
            <span aria-hidden="true" className="flex size-7 items-center justify-center rounded-[7px] bg-recessed text-label">
              <PlusIcon className="size-4" />
            </span>
            <span className="text-lg font-[510] text-text">Tambah nomor</span>
          </BaseButton>
        </li>
      </ul>
      <div className="mx-5 my-3 h-px bg-hairline" />
      <div className="flex items-center justify-between gap-4 px-5 pb-2">
        <span className="text-lg font-[510] text-text">Tema</span>
        <SegmentedControl aria-label="Tema" value={theme} onValueChange={(v) => v && setTheme(v as Theme)} className="relative isolate flex h-9 rounded-lg bg-recessed p-0.5">
          <SegmentedControlIndicator className="absolute top-(--segmented-control-indicator-top) left-0 -z-10 h-(--segmented-control-indicator-height) w-(--segmented-control-indicator-width) translate-x-(--segmented-control-indicator-left) rounded-md bg-control shadow-[0_0_0_1px_var(--line),var(--shadow-xs)] transition-[translate,width] duration-200 ease-[cubic-bezier(0.77,0,0.175,1)] motion-reduce:transition-none" />
          {THEMES.map((t) => (
            <SegmentedControlItem
              key={t.id}
              value={t.id}
              className="flex h-8 cursor-default items-center gap-1.5 rounded-md px-2.5 text-sm font-[510] text-subtle outline-none focus-visible:outline-2 focus-visible:outline-brand data-checked:text-strong [&_svg]:size-4"
            >
              {THEME_ICON[t.id]}
              {THEME_SHORT[t.id]}
            </SegmentedControlItem>
          ))}
        </SegmentedControl>
      </div>
    </Sheet>
  );
}

// The sidebar's edge: invisible until hovered (after a beat), dragged or focused. Double-click or Enter collapses it.
const EDGE =
  "relative z-10 w-px bg-transparent outline-none transition-colors duration-150 data-hovering:bg-brand data-hovering:delay-150 data-dragging:bg-brand data-dragging:delay-0 focus-visible:bg-brand focus-visible:outline-2 focus-visible:outline-brand motion-reduce:transition-none";

const MOD = typeof navigator !== "undefined" && /Mac|iPhone|iPad/.test(navigator.platform) ? "⌘" : "Ctrl";

const typing = (t: EventTarget | null) => t instanceof HTMLElement && !!t.closest("input, textarea, select, [contenteditable='true']");

/** The app frame: a sidebar on the page, and the view in an inset panel beside it (a drawer below lg). */
export function Shell({ accounts, current, route, children }: { accounts: Account[]; current: Account; route: Route; children: ReactNode }) {
  const [menu, setMenu] = useState(false);
  const [palette, setPalette] = useState(false);
  const [adding, setAdding] = useState<{ start?: Account } | null>(null);
  const addNumber = useCallback((start?: Account) => setAdding({ start }), []);
  const shell = useMemo(() => ({ openMenu: () => setMenu(true), openPalette: () => setPalette(true), addNumber, account: current.label }), [current.label, addNumber]);
  const wide = useMediaQuery("(min-width: 1024px)");
  const [frame] = useState(createResizableController);
  const sidebarWidth = useFixedWidth(frame, "shell-sidebar", wide);
  // The width eases only when the button or [ toggles it; a drag follows the pointer as is.
  const [easing, setEasing] = useState(false);
  const easeTimer = useRef(0);
  const toggleSidebar = useCallback(() => {
    window.clearTimeout(easeTimer.current);
    setEasing(true);
    requestAnimationFrame(() => {
      if (!frame.isCollapsed("shell-sidebar")) return void frame.collapse("shell-sidebar");
      frame.expand("shell-sidebar");
      const px = sidebarWidth.width();
      if (px) frame.resize("shell-sidebar", `${Math.round(px)}px`);
    });
    easeTimer.current = window.setTimeout(() => setEasing(false), 260);
  }, [frame, sidebarWidth]);
  const wideRef = useRef(wide);
  wideRef.current = wide;

  // ⌘K opens the palette; G then I, S, T, N or C jumps between pages, as in Linear.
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
      if (key === "[" && wideRef.current && !e.repeat && !(e.target instanceof Element && e.target.closest('[role="menu"], [role="listbox"], [role="dialog"]'))) {
        e.preventDefault();
        toggleSidebar();
        return;
      }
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
  }, [current.id, toggleSidebar]);

  const main = (
    <div className="flex h-full min-w-0 flex-1 flex-col lg:py-2 lg:pr-2">
      <main className="flex min-h-0 flex-1 flex-col overflow-clip bg-surface lg:rounded-2xl lg:shadow-[0_0_0_1px_var(--line),var(--shadow-card)]">{children}</main>
    </div>
  );

  return (
    <ShellContext.Provider value={shell}>
      {/* Relative and clipped: a switch's hidden input is absolute with no positioned parent, so far down a long list it stretched the document and the whole shell slid up. Only the page bodies scroll. */}
      <div className="relative flex h-dvh flex-col overflow-clip bg-canvas lg:flex-row">
        {/* One tree at every width, so the page never remounts at the breakpoint. Below lg the sidebar hides (the bottom bar takes over) and the edge is off. */}
        <Resizable
          aria-label="Tata letak"
          autoSaveId="wa-hub:shell"
          controller={frame}
          disabled={!wide}
          onLayoutCommit={sidebarWidth.remember}
          className={clsx("min-h-0 min-w-0 flex-1", easing && "frame-easing")}
        >
          <ResizablePanel id="shell-sidebar" defaultSize="272px" minSize="240px" maxSize="340px" collapsible collapsedSize="60px" className="min-w-0 overflow-hidden max-lg:hidden">
            {(s) => (
              <aside aria-label="Sidebar" data-agent-hidden={!wide || undefined} className="h-full">
                <Sidebar accounts={accounts} current={current} route={route} collapsed={wide && s.collapsed} onToggle={toggleSidebar} onSearch={() => setPalette(true)} onAdd={() => addNumber()} />
              </aside>
            )}
          </ResizablePanel>
          <ResizableHandle aria-label="Ubah lebar sidebar" className={clsx(EDGE, "max-lg:hidden")} />
          <ResizablePanel id="shell-main" minSize="480px" className="flex min-w-0 max-lg:grow! max-lg:basis-full!">
            {main}
          </ResizablePanel>
        </Resizable>
        <BottomNav current={current} route={route} hidden={wide} />
        <AccountSheet open={menu} onOpenChange={setMenu} accounts={accounts} current={current} route={route} onAdd={() => addNumber()} />
        <Toasts />
        {palette && (
          <Suspense>
            <Palette open={palette} onOpenChange={setPalette} accounts={accounts} current={current} onAdd={() => addNumber()} />
          </Suspense>
        )}
        {adding && (
          <Suspense>
            <AddNumberDialog open onOpenChange={(o) => !o && setAdding(null)} start={adding.start} />
          </Suspense>
        )}
      </div>
    </ShellContext.Provider>
  );
}
