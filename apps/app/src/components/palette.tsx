import { Command, CommandEmpty, CommandGroup, CommandGroupLabel, CommandInput, CommandItem, CommandItemIcon, CommandList, CommandSeparator } from "@ui-sdk/react/command";
import { Dialog, DialogBackdrop, DialogContent, DialogTitle } from "@ui-sdk/react/dialog";
import { CheckIcon, DesktopIcon, MagnifyingGlassIcon, MoonIcon, PlusIcon, SunIcon, UserIcon, UsersThreeIcon } from "@phosphor-icons/react";
import type { ReactNode } from "react";
import { useResource } from "../lib/api.ts";
import { chatName, waNumber } from "../lib/format.ts";
import { chatsPath } from "../lib/paths.ts";
import { href, navigate } from "../lib/router.ts";
import { setTheme, THEMES, useTheme, type Theme } from "../lib/theme.ts";
import type { Account, ChatPage } from "../lib/types.ts";
import { PAGES } from "../shell.tsx";
import { Kbd } from "../ui/page.tsx";

const THEME_ICON: Record<Theme, ReactNode> = { system: <DesktopIcon />, light: <SunIcon />, dark: <MoonIcon /> };

const GROUP_LABEL = "px-2 pt-2 pb-1 text-xs font-medium text-subtle";
const ITEM =
  "flex h-9 cursor-default items-center gap-2.5 rounded-lg px-2 text-sm text-text outline-none data-highlighted:bg-tint data-disabled:opacity-50 [&_[data-slot=command-item-icon]]:text-subtle [&_svg]:size-4";

/** ⌘K: jump to a page, a chat, an account or a theme. */
export function Palette({
  open,
  onOpenChange,
  accounts,
  current,
  onAdd,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  accounts: Account[];
  current: Account;
  onAdd?: () => void;
}) {
  const theme = useTheme();
  const recent = useResource<ChatPage>(chatsPath(current.id, { tab: "all", sort: null, kind: null, late: false }), { maxAge: 30_000 });
  const chats = recent.data?.chats ?? [];

  const run = (value: string) => {
    const [kind, arg = ""] = value.split(":");
    if (kind === "page") navigate(href(current.id, arg));
    else if (kind === "chat") navigate(href(current.id, `chat/${arg}`));
    else if (kind === "account") navigate(href(arg));
    else if (kind === "theme") setTheme(arg as Theme);
    else if (kind === "add") onAdd?.();
    onOpenChange(false);
  };

  return (
    <Dialog open={open} onOpenChange={(o) => onOpenChange(o)}>
      <DialogBackdrop className="fixed inset-0 z-40 bg-(--scrim)" />
      <DialogContent className="fixed top-[12vh] left-1/2 z-50 flex max-h-[min(30rem,76vh)] w-[min(40rem,calc(100vw-2rem))] -translate-x-1/2 flex-col overflow-hidden rounded-2xl bg-control text-text shadow-[0_0_0_1px_var(--line),var(--shadow-lg)] outline-none">
        <DialogTitle className="sr-only">Perintah</DialogTitle>
        <Command onAction={run} className="flex min-h-0 flex-col">
          <div className="flex h-12 shrink-0 items-center gap-2.5 border-b border-hairline px-4">
            <MagnifyingGlassIcon aria-hidden="true" className="size-4 shrink-0 text-subtle" />
            <CommandInput
              aria-label="Cari halaman, chat atau perintah"
              placeholder="Cari halaman, chat atau perintah…"
              className="h-full min-w-0 flex-1 bg-transparent text-lg text-strong max-md:text-base outline-none placeholder:text-placeholder"
            />
            <Kbd>Esc</Kbd>
          </div>
          <CommandEmpty className="hidden px-4 py-10 text-center text-sm text-subtle data-empty:block">Tidak ada yang cocok</CommandEmpty>
          <CommandList className="min-h-0 overflow-y-auto overscroll-contain p-1.5">
            <CommandGroup>
              <CommandGroupLabel className={GROUP_LABEL}>Buka</CommandGroupLabel>
              {PAGES.map((p) => (
                <CommandItem key={p.view} value={`page:${p.path}`} keywords={[p.view]} className={ITEM}>
                  <CommandItemIcon>{p.icon}</CommandItemIcon>
                  <span className="flex-1">{p.label}</span>
                  <span className="flex gap-1">
                    <Kbd>G</Kbd>
                    <Kbd>{p.key.toUpperCase()}</Kbd>
                  </span>
                </CommandItem>
              ))}
              {onAdd && (
                <CommandItem value="add:number" keywords={["tambah", "nomor", "akun", "add", "number"]} className={ITEM}>
                  <CommandItemIcon>
                    <PlusIcon />
                  </CommandItemIcon>
                  <span className="flex-1">Tambah nomor</span>
                </CommandItem>
              )}
            </CommandGroup>
            {chats.length > 0 && (
              <>
                <CommandSeparator className="mx-2 my-1 h-px bg-hairline" />
                <CommandGroup>
                  <CommandGroupLabel className={GROUP_LABEL}>Chat terbaru</CommandGroupLabel>
                  {chats.slice(0, 50).map((c) => {
                    const name = chatName(c);
                    const number = c.kind === "dm" ? waNumber(c.waId) : null;
                    return (
                      <CommandItem key={c.id} value={`chat:${c.id}`} keywords={[c.waId ?? "", number ?? ""]} className={ITEM}>
                        <CommandItemIcon>{c.kind === "group" ? <UsersThreeIcon /> : <UserIcon />}</CommandItemIcon>
                        <span className="min-w-0 flex-1 truncate">{name}</span>
                        {number && number !== name && <span className="shrink-0 text-xs text-subtle tabular-nums max-sm:hidden">{number}</span>}
                      </CommandItem>
                    );
                  })}
                </CommandGroup>
              </>
            )}
            {accounts.length > 1 && (
              <>
                <CommandSeparator className="mx-2 my-1 h-px bg-hairline" />
                <CommandGroup>
                  <CommandGroupLabel className={GROUP_LABEL}>Ganti nomor</CommandGroupLabel>
                  {accounts.map((a) => (
                    <CommandItem key={a.id} value={`account:${a.id}`} disabled={a.id === current.id} className={ITEM}>
                      <span aria-hidden="true" className="flex size-4 items-center justify-center rounded-[4px] bg-strong text-2xs font-semibold text-canvas">
                        {a.label.slice(0, 1).toUpperCase()}
                      </span>
                      <span className="flex-1">{a.label}</span>
                      {a.id === current.id && <CheckIcon aria-hidden="true" className="text-subtle" />}
                    </CommandItem>
                  ))}
                </CommandGroup>
              </>
            )}
            <CommandSeparator className="mx-2 my-1 h-px bg-hairline" />
            <CommandGroup>
              <CommandGroupLabel className={GROUP_LABEL}>Tema</CommandGroupLabel>
              {THEMES.map((t) => (
                <CommandItem key={t.id} value={`theme:${t.id}`} keywords={["tema", "theme", "mode"]} className={ITEM}>
                  <CommandItemIcon>{THEME_ICON[t.id]}</CommandItemIcon>
                  <span className="flex-1">{t.label}</span>
                  {theme === t.id && <CheckIcon aria-hidden="true" className="text-subtle" />}
                </CommandItem>
              ))}
            </CommandGroup>
          </CommandList>
        </Command>
      </DialogContent>
    </Dialog>
  );
}
