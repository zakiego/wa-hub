import { Button as BaseButton } from "@ui-sdk/react/button";
import { Select, SelectContent, SelectItem, SelectLabel, SelectTrigger, SelectValue } from "@ui-sdk/react/select";
import { CaretUpDownIcon, ChartBarIcon, CheckIcon, ListIcon, PulseIcon, TrayIcon } from "@phosphor-icons/react";
import { clsx } from "clsx";
import { useState, type ReactNode } from "react";
import { compact, num } from "./lib/format.ts";
import { href, linkClick, navigate, type Route } from "./lib/router.ts";
import type { Account } from "./lib/types.ts";
import { IconButton } from "./ui/button.tsx";
import { Dot, Toasts } from "./ui/misc.tsx";
import { Panel } from "./ui/popups.tsx";

export const healthTone = (a: Account) => (a.health.ok ? "ok" : a.health.socket === "parked" || a.health.error ? "bad" : "warn");

function Monogram({ label }: { label: string }) {
  return (
    <span aria-hidden="true" className="flex size-6 shrink-0 items-center justify-center rounded-md bg-strong text-[11px] font-semibold text-canvas">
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
      <SelectTrigger className="flex h-10 w-full min-w-0 cursor-default items-center gap-2.5 rounded-lg px-2 text-left outline-none hover:bg-tint focus-visible:outline-2 focus-visible:outline-brand data-open:bg-tint">
        <Monogram label={current.label} />
        <span className="min-w-0 flex-1 truncate text-sm font-semibold text-strong">
          <SelectValue />
        </span>
        <Dot tone={healthTone(current)} />
        <CaretUpDownIcon aria-hidden="true" className="size-3.5 shrink-0 text-subtle" />
      </SelectTrigger>
      <SelectContent
        sideOffset={6}
        className="popup switcher z-50 w-(--anchor-width) min-w-56 rounded-lg bg-control p-1.5 shadow-[0_0_0_1px_var(--line),var(--shadow-lg)] outline-none"
      >
        {accounts.map((a) => (
          <SelectItem
            key={a.id}
            value={a.id}
            label={a.label}
            className="flex min-h-9 cursor-default items-center gap-2.5 rounded-md px-2 text-sm outline-none data-highlighted:bg-tint"
          >
            <Monogram label={a.label} />
            <span className="min-w-0 flex-1 truncate">{a.label}</span>
            {a.counts && a.counts.unanswered > 0 && (
              <span className="text-xs font-medium text-label tabular-nums">{compact(a.counts.unanswered)}</span>
            )}
            <Dot tone={healthTone(a)} />
            <CheckIcon aria-hidden="true" className={clsx("size-3.5 shrink-0", a.id === current.id ? "text-text" : "invisible")} />
          </SelectItem>
        ))}
      </SelectContent>
    </Select>
  );
}

function NavLink({ to, active, icon, label, count, onNavigate }: { to: string; active: boolean; icon: ReactNode; label: string; count?: number; onNavigate?: () => void }) {
  return (
    <BaseButton
      render={<a href={to} aria-current={active ? "page" : undefined} />}
      onClick={(e) => {
        linkClick(e);
        onNavigate?.();
      }}
      className={clsx(
        "flex h-[34px] cursor-default items-center gap-2.5 rounded-lg px-3 text-sm font-medium outline-none focus-visible:outline-2 focus-visible:outline-brand",
        active ? "bg-recessed text-strong" : "text-label hover:bg-recessed hover:text-text",
        "[&_svg]:size-4 [&_svg]:shrink-0",
      )}
    >
      <span className={active ? "text-text" : "text-subtle"}>{icon}</span>
      <span className="flex-1">{label}</span>
      {count != null && count > 0 && (
        <span aria-hidden="true" className="text-xs text-label tabular-nums">
          {num(count)}
        </span>
      )}
    </BaseButton>
  );
}

function Sidebar({ accounts, current, route, onNavigate }: { accounts: Account[]; current: Account; route: Route; onNavigate?: () => void }) {
  return (
    <div className="flex h-full flex-col">
      <div className="flex h-[58px] shrink-0 items-center border-b border-line px-2.5">
        <AccountSwitcher accounts={accounts} current={current} route={route} />
      </div>
      <nav aria-label="Menu" className="flex flex-col gap-1 p-3.5">
        <NavLink to={href(current.id)} active={route.view === "inbox"} icon={<TrayIcon />} label="Inbox" count={current.counts?.unanswered} onNavigate={onNavigate} />
        <NavLink to={href(current.id, "stats")} active={route.view === "stats"} icon={<ChartBarIcon />} label="Statistik" onNavigate={onNavigate} />
        <NavLink to={href(current.id, "status")} active={route.view === "status"} icon={<PulseIcon />} label="Status" onNavigate={onNavigate} />
      </nav>
    </div>
  );
}

/** The app frame: a 240 px sidebar from lg up, a drawer behind a menu button below it. */
export function Shell({
  accounts,
  current,
  route,
  hideTopBar,
  children,
}: {
  accounts: Account[];
  current: Account;
  route: Route;
  hideTopBar?: boolean;
  children: ReactNode;
}) {
  const [menu, setMenu] = useState(false);
  const title = route.view === "stats" ? "Statistik" : route.view === "status" ? "Status" : "Inbox";
  return (
    <div className="flex h-dvh overflow-hidden bg-canvas">
      <aside className="hidden w-60 shrink-0 border-r border-line lg:block">
        <Sidebar accounts={accounts} current={current} route={route} />
      </aside>
      <Panel open={menu} onOpenChange={setMenu} side="left" title="Menu">
        <Sidebar accounts={accounts} current={current} route={route} onNavigate={() => setMenu(false)} />
      </Panel>
      <div className="flex min-w-0 flex-1 flex-col">
        <header
          className={clsx(
            "flex h-[52px] shrink-0 items-center gap-2 border-b border-line px-2 pt-[env(safe-area-inset-top)] lg:hidden",
            hideTopBar && "max-md:hidden",
          )}
        >
          <IconButton aria-label="Buka menu" onClick={() => setMenu(true)}>
            <ListIcon />
          </IconButton>
          <span className="min-w-0 truncate text-sm font-semibold text-strong">{title}</span>
          <span className="ml-auto flex min-w-0 items-center gap-2 pr-2 text-[13px] text-label">
            <span className="truncate">{current.label}</span>
            <Dot tone={healthTone(current)} />
          </span>
        </header>
        <main className="flex min-h-0 flex-1 flex-col">{children}</main>
      </div>
      <Toasts />
    </div>
  );
}
