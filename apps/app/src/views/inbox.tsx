import { Input as BaseInput, InputClear, InputGroup } from "@ui-sdk/react/input";
import { Listbox, ListboxItem } from "@ui-sdk/react/listbox";
import { Menu, MenuCheckboxItem, MenuGroupLabel, MenuItem, MenuItemIndicator, MenuRadioGroup, MenuRadioItem, MenuTrigger } from "@ui-sdk/react/menu";
import { useShortcut } from "@ui-sdk/react/shortcuts";
import { createResizableController, Resizable, ResizableHandle, ResizablePanel } from "@ui-sdk/react/resizable";
import { Tabs, TabsIndicator, TabsList, TabsPanel, TabsTab } from "@ui-sdk/react/tabs";
import { ArrowsDownUpIcon, LinkIcon, CheckIcon, ChecksIcon, FunnelSimpleIcon, MagnifyingGlassIcon, SealCheckIcon, TrayIcon, WarningCircleIcon, XIcon } from "@phosphor-icons/react";
import { clsx } from "clsx";
import { lazy, Suspense, useCallback, useContext, useEffect, useRef, useState, type CSSProperties } from "react";
import { api, load, peek, prefetch, useResource } from "../lib/api.ts";
import { chatsPath, DEFAULT_SORT, loadThread, threadPath, warmCode, type ListView } from "../lib/paths.ts";
import { chatName, compact, listTime, previewBody, snippetParts } from "../lib/format.ts";
import { useFixedWidth, useMediaQuery } from "../lib/hooks.ts";
import { href, navigate } from "../lib/router.ts";
import type { Account, Chat, ChatPage, SearchResult, Tab } from "../lib/types.ts";
import { Button, buttonClass } from "../ui/button.tsx";
import { ChatAvatar, Empty, PageBoundary, Skeleton, ThreadSkeleton } from "../ui/misc.tsx";
import { Kbd, PageHeader, ShellContext } from "../ui/page.tsx";
import { MenuLine, MenuPopup } from "../ui/popups.tsx";

const ThreadView = lazy(() => loadThread().then((m) => ({ default: m.ThreadView })));

/** What the thread pane shows while its code loads: the same frame, empty. */
function ThreadLoading() {
  return (
    <div className="flex min-h-0 flex-1 flex-col bg-surface">
      <div className="box-content flex h-[52px] shrink-0 items-center gap-2.5 border-b border-hairline pt-[env(safe-area-inset-top)] pr-3 pl-12 md:pl-4">
        <span className="skeleton block size-9 rounded-full md:size-7" />
        <Skeleton className="w-32" />
      </div>
      <div className="min-h-0 flex-1 px-3 md:px-6">
        <ThreadSkeleton />
      </div>
      <div className="min-h-11 shrink-0 border-t border-hairline pb-[env(safe-area-inset-bottom)] max-md:min-h-14" />
    </div>
  );
}

// Semua comes first and opens by default; the URL leaves it out.
const TABS: Array<{ id: Tab; label: string }> = [
  { id: "all", label: "Semua" },
  { id: "unanswered", label: "Belum dibalas" },
];

// The first sort of each tab is its default (DEFAULT_SORT), so the URL leaves it out. `short` is what the button shows.
const SORTS: Partial<Record<Tab, Array<{ id: string; label: string; short: string }>>> = {
  unanswered: [
    { id: "newest", label: "Paling baru", short: "Terbaru" },
    { id: "oldest", label: "Paling lama menunggu", short: "Terlama" },
    { id: "most", label: "Pesan terbanyak", short: "Terbanyak" },
  ],
  all: [
    { id: "recent", label: "Aktivitas terbaru", short: "Terbaru" },
    { id: "oldest", label: "Aktivitas terlama", short: "Terlama" },
    { id: "name", label: "Nama A–Z", short: "Nama" },
  ],
};
const KINDS = [
  { id: "any", label: "Semua chat" },
  { id: "dm", label: "Chat pribadi" },
  { id: "group", label: "Grup" },
] as const;

export function readListView(params: URLSearchParams): ListView {
  const raw = params.get("tab");
  const tab: Tab = raw === "unanswered" ? raw : "all";
  const sorts = (SORTS[tab] ?? []).filter((x) => x.id !== DEFAULT_SORT[tab]);
  const sort = sorts.find((x) => x.id === params.get("sort"))?.id ?? null;
  const k = params.get("kind");
  const kind = tab !== "unanswered" && (k === "dm" || k === "group") ? k : null;
  const late = tab === "unanswered" && params.get("late") === "1";
  return { tab, sort, kind, late };
}

const listQuery = (v: ListView, q?: string) => ({
  tab: v.tab === "all" ? null : v.tab,
  sort: v.sort,
  kind: v.kind,
  late: v.late ? 1 : null,
  q: q || null,
});

const STAGGER = [0, 30, 55, 75, 90, 100];

// Rows sit inset with a rounded highlight, as in Linear's inbox. Hover and keyboard focus share one tint; the open chat is a
// raised chip (white, hairline ring, soft shadow), marked through aria-selected.
// On a phone the rows grow taller, sized for a thumb and read at arm's length.
const PHONE_ROW = "max-md:min-h-[72px] max-md:gap-3.5";
const ROW_RAISED = "aria-selected:bg-surface aria-selected:shadow-[0_0_0_1px_var(--line),var(--shadow-card)] dark:aria-selected:bg-tint";
const ROW =
  "mx-2 flex min-h-14 cursor-default items-center gap-3 rounded-xl px-2.5 outline-none hover:bg-tint data-highlighted:bg-tint aria-selected:hover:bg-surface aria-selected:data-highlighted:bg-surface dark:aria-selected:hover:bg-tint dark:aria-selected:data-highlighted:bg-tint focus-visible:outline-1 focus-visible:-outline-offset-1 focus-visible:outline-brand group-focus-visible/list:data-highlighted:outline-1 group-focus-visible/list:data-highlighted:-outline-offset-1 group-focus-visible/list:data-highlighted:outline-brand " +
  ROW_RAISED;

function ChatRow({ account, chat, now, tz, i }: { account: string; chat: Chat; now: number; tz: string; i?: number }) {
  const p = chat.lastPreview;
  // A chat list like WhatsApp's own: the time of the last message, and a count of messages not answered yet.
  const waiting = chat.needsReply && chat.unansweredCount > 0;
  const sender = p && chat.kind === "group" && p.direction === "in" && p.type !== "system" && p.senderName ? `${p.senderName}: ` : "";
  const name = chatName(chat);
  const right = chat.lastMessageAt ? listTime(chat.lastMessageAt, now, tz) : "";
  return (
    <ListboxItem
      value={String(chat.id)}
      label={name}
      onPointerEnter={(e) => {
        const t = window.setTimeout(() => {
          warmCode("chat");
          prefetch(threadPath(account, chat.id), 30_000);
        }, 120);
        e.currentTarget.addEventListener("pointerleave", () => window.clearTimeout(t), { once: true });
      }}
      data-chat={chat.id}
      className={clsx(ROW, PHONE_ROW, i != null && "list-enter")}
      style={i != null ? ({ "--delay": `${STAGGER[Math.min(i, STAGGER.length - 1)]}ms` } as CSSProperties) : undefined}
    >
      <ChatAvatar account={account} chat={chat} className="size-11 text-base md:size-9 md:text-xs" />
      <span className="flex min-w-0 flex-1 flex-col gap-0.5 py-2">
        <span className="flex items-baseline gap-2">
          <span className={clsx("min-w-0 flex-1 truncate text-sm leading-5 max-md:text-base max-md:leading-[22px]", waiting ? "font-semibold text-strong" : "font-medium text-text")}>{name}</span>
          <span className="sr-only">, </span>
          <span className={clsx("flex shrink-0 items-center gap-1 text-xs tabular-nums", waiting ? "font-medium text-send" : "text-subtle")}>{right}</span>
        </span>
        <span className="sr-only">, </span>
        <span className={clsx("flex items-center gap-1.5 text-sm leading-5", waiting ? "text-label" : "text-subtle")}>
          {p?.direction === "out" && p.type !== "system" && (
            <>
              <ChecksIcon aria-hidden="true" className="size-3.5 shrink-0 text-subtle" />
              <span className="sr-only">Kamu: </span>
            </>
          )}
          <span className="min-w-0 flex-1 truncate">
            {sender}
            {previewBody(p) || " "}
          </span>
          {waiting && (
            <>
              <span className="sr-only">, </span>
              <span className="flex h-[18px] min-w-[18px] shrink-0 items-center justify-center rounded-full bg-send px-1.5 text-2xs font-semibold text-on-send tabular-nums max-md:h-5 max-md:min-w-5">
                {compact(chat.unansweredCount)}
                <span className="sr-only"> belum dibalas</span>
              </span>
            </>
          )}
        </span>
      </span>
    </ListboxItem>
  );
}

function RowSkeletons() {
  return (
    <div aria-busy="true" aria-label="Memuat chat" className="flex flex-col gap-1 py-2">
      {["w-32", "w-24", "w-40", "w-28", "w-36", "w-20"].map((w) => (
        <span key={w} className="mx-2 flex h-14 items-center gap-3 px-2.5 max-md:h-[72px] max-md:gap-3.5">
          <span className="skeleton block size-9 shrink-0 rounded-full max-md:size-11" />
          <span className="flex flex-1 flex-col gap-2.5">
            <Skeleton className={w} />
            <Skeleton className="w-4/5" />
          </span>
        </span>
      ))}
    </div>
  );
}

function ChatList({
  account,
  tz,
  view,
  activeId,
  onChats,
  onStep,
}: {
  account: string;
  tz: string;
  view: ListView;
  activeId: number | null;
  onChats: (chats: Chat[]) => void;
  onStep: (dir: 1 | -1) => void;
}) {
  const { tab } = view;
  const path = chatsPath(account, view);
  const cached = peek<ChatPage>(path);
  const [chats, setChats] = useState<Chat[] | null>(cached?.chats ?? null);
  const [cursor, setCursor] = useState<string | null>(cached?.nextCursor ?? null);
  const [now, setNow] = useState(cached?.now ?? Date.now());
  const [state, setState] = useState<"idle" | "loading" | "error">(cached ? "idle" : "loading");
  const animate = useRef(!cached);
  const [error, setError] = useState("");
  const pages = useRef(1);
  const end = useRef<HTMLDivElement>(null);
  const box = useRef<HTMLDivElement>(null);

  useEffect(() => onChats(chats ?? []), [chats, onChats]);
  // J and K move the open chat; keep it in view without animating (it happens many times a minute).
  // Only when the open chat changes (or first shows up), not on every poll or appended page.
  const scrolledTo = useRef<number | null>(null);
  useEffect(() => {
    if (activeId == null || scrolledTo.current === activeId) return;
    const row = box.current?.querySelector(`[data-chat="${activeId}"]`);
    if (!row) return;
    row.scrollIntoView({ block: "nearest" });
    scrolledTo.current = activeId;
  }, [activeId, chats]);

  const loadFirst = useCallback(async () => {
    try {
      const page = await load<ChatPage>(path);
      setChats(page.chats);
      setCursor(page.nextCursor);
      setNow(page.now);
      pages.current = 1;
      setState("idle");
    } catch (e) {
      setError((e as Error).message);
      setState("error");
    }
  }, [path]);

  useEffect(() => {
    void loadFirst();
    const t = setInterval(() => {
      if (document.visibilityState === "visible" && pages.current === 1) void loadFirst();
    }, 30_000);
    window.addEventListener("wa-hub:changed", loadFirst);
    return () => {
      clearInterval(t);
      window.removeEventListener("wa-hub:changed", loadFirst);
    };
  }, [loadFirst]);

  const more = useCallback(async () => {
    if (!cursor || state === "loading") return;
    setState("loading");
    try {
      const page = await api<ChatPage>(`${path}&cursor=${encodeURIComponent(cursor)}`);
      setChats((have) => {
        const seen = new Set((have ?? []).map((c) => c.id));
        return [...(have ?? []), ...page.chats.filter((c) => !seen.has(c.id))];
      });
      setCursor(page.nextCursor);
      pages.current++;
      setState("idle");
    } catch (e) {
      setError((e as Error).message);
      setState("error");
    }
  }, [path, cursor, state]);

  useEffect(() => {
    const el = end.current;
    if (!el || !cursor || state !== "idle") return;
    const io = new IntersectionObserver((entries) => entries.some((e) => e.isIntersecting) && void more(), { rootMargin: "600px 0px" });
    io.observe(el);
    return () => io.disconnect();
  }, [cursor, state, more]);

  if (chats == null) {
    if (state === "error") {
      return (
        <Empty icon={<WarningCircleIcon />} action={<Button onClick={() => loadFirst()}>Coba lagi</Button>}>
          {error}
        </Empty>
      );
    }
    return <RowSkeletons />;
  }
  if (chats.length === 0) {
    if (view.late || view.kind) return <Empty icon={<FunnelSimpleIcon />}>Tidak ada chat yang cocok</Empty>;
    if (tab === "unanswered") return <Empty icon={<SealCheckIcon />}>Semua chat sudah dibalas</Empty>;
    return <Empty icon={<TrayIcon />}>Belum ada chat</Empty>;
  }
  const label = TABS.find((t) => t.id === tab)!.label;
  return (
    <div
      ref={box}
      // The list's typeahead would claim J or K whenever a chat name starts with one; here they move the open chat.
      onKeyDownCapture={(e) => {
        const k = e.key.toLowerCase();
        if ((k !== "j" && k !== "k") || e.metaKey || e.ctrlKey || e.altKey || e.shiftKey || e.repeat || e.nativeEvent.isComposing) return;
        e.preventDefault();
        e.stopPropagation();
        onStep(k === "j" ? 1 : -1);
      }}
    >
      <Listbox
        aria-label={`Chat ${label.toLowerCase()}`}
        activation="manual"
        value={activeId != null ? String(activeId) : null}
        onValueChange={(v) => v && navigate(href(account, `chat/${v}`, listQuery(view)))}
        className="group/list flex flex-col gap-1 py-2 outline-none"
      >
        {chats.map((c, i) => (
          <ChatRow key={c.id} account={account} chat={c} now={now} tz={tz} i={animate.current ? i : undefined} />
        ))}
      </Listbox>
      <div ref={end} className="flex min-h-12 items-center justify-center">
        {state === "loading" && <span className="text-xs text-subtle">Memuat…</span>}
        {state === "error" && (
          <Button size="sm" onClick={() => setState("idle")}>
            Gagal memuat. Coba lagi
          </Button>
        )}
      </div>
    </div>
  );
}

function Snippet({ text }: { text: string }) {
  return (
    <span className="line-clamp-2 break-words [overflow-wrap:anywhere]">
      {snippetParts(text).map((p, i) => (p.hit ? <mark key={i}>{p.text}</mark> : <span key={i}>{p.text}</span>))}
    </span>
  );
}

function SearchResults({ account, tz, q, activeId }: { account: string; tz: string; q: string; activeId: number | null }) {
  const res = useResource<SearchResult>(`/accounts/${account}/search?q=${encodeURIComponent(q)}`);
  const now = Date.now();
  if (!res.data || res.data.q !== q) {
    if (res.error) return <Empty icon={<WarningCircleIcon />}>{res.error.message}</Empty>;
    return <RowSkeletons />;
  }
  const { chats, messages } = res.data;
  if (chats.length === 0 && messages.length === 0) return <Empty icon={<MagnifyingGlassIcon />}>Tidak ada yang cocok dengan “{q}”</Empty>;
  return (
    <div className="flex flex-col gap-1 pb-4">
      {chats.length > 0 && (
        <>
          <h2 id="hasil-chat" className="px-[1.125rem] pt-3 pb-1 text-xs font-medium text-subtle">
            Chat
          </h2>
          <Listbox
            aria-labelledby="hasil-chat"
            activation="manual"
            value={activeId != null ? String(activeId) : null}
            onValueChange={(v) => v && navigate(href(account, `chat/${v}`, { q }))}
            className="flex flex-col gap-1 outline-none"
          >
            {chats.map((c) => (
              <ChatRow key={c.id} account={account} chat={c} now={now} tz={tz} />
            ))}
          </Listbox>
        </>
      )}
      {messages.length > 0 && (
        <>
          <h2 id="hasil-pesan" className="px-[1.125rem] pt-3 pb-1 text-xs font-medium text-subtle">
            Pesan
          </h2>
          <Listbox
            aria-labelledby="hasil-pesan"
            activation="manual"
            onValueChange={(v) => {
              const hit = messages.find((m) => String(m.id) === v);
              if (hit) navigate(href(account, `chat/${hit.chatId}`, { around: hit.id, q }));
            }}
            className="flex flex-col gap-1 outline-none"
          >
            {messages.map((m) => {
              const name = m.chat ? chatName(m.chat) : "Chat";
              return (
                <ListboxItem
                  key={m.id}
                  value={String(m.id)}
                  label={name}
                  className="mx-2 flex cursor-default flex-col gap-0.5 rounded-xl px-2.5 py-2.5 outline-none hover:bg-tint data-highlighted:bg-tint max-md:py-3"
                >
                  <span className="flex items-baseline gap-2">
                    <span className="min-w-0 flex-1 truncate text-sm font-medium text-text">{name}</span>
                    <span className="sr-only">, </span>
                    <span className="shrink-0 text-xs text-subtle tabular-nums">{listTime(m.sentAt, now, tz)}</span>
                  </span>
                  <span className="sr-only">, </span>
                  <span className="flex items-start gap-1.5 text-sm text-subtle">
                    {m.direction === "out" && <ChecksIcon aria-hidden="true" className="mt-0.5 size-4 shrink-0 text-subtle" />}
                    <Snippet text={m.snippet} />
                  </span>
                </ListboxItem>
              );
            })}
          </Listbox>
        </>
      )}
    </div>
  );
}

function SearchBox({ account, q }: { account: string; q: string }) {
  const [text, setText] = useState(q);
  const input = useRef<HTMLInputElement>(null);
  useEffect(() => setText(q), [q]);
  useEffect(() => {
    if (text.trim() === q) return;
    const t = setTimeout(() => navigate(href(account, "", { q: text.trim() }), { replace: true }), 250);
    return () => clearTimeout(t);
  }, [text, q, account]);
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== "/" || e.metaKey || e.ctrlKey || e.altKey) return;
      if (e.target instanceof HTMLElement && e.target.closest("input, textarea, select, [contenteditable='true']")) return;
      e.preventDefault();
      input.current?.focus();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, []);
  return (
    <InputGroup className="relative flex items-center">
      <MagnifyingGlassIcon aria-hidden="true" className="pointer-events-none absolute left-3 size-4 text-subtle" />
      <BaseInput
        ref={input}
        type="search"
        aria-label="Cari chat atau pesan"
        aria-keyshortcuts="/"
        placeholder="Cari chat atau pesan…"
        value={text}
        onValueChange={setText}
        onKeyDown={(e) => e.key === "Escape" && (text ? setText("") : input.current?.blur())}
        className="peer h-9 w-full rounded-xl bg-control pr-9 pl-9 text-sm text-text ring-edge outline-none transition-shadow duration-150 placeholder:text-placeholder focus-visible:shadow-[0_0_0_1px_var(--subtle),0_0_0_4px_var(--tint)] focus-visible:outline-none max-md:h-11 max-md:text-base motion-reduce:transition-none [&::-webkit-search-cancel-button]:hidden"
      />
      {!text && (
        <span aria-hidden="true" className="pointer-events-none absolute right-2.5 max-md:hidden peer-focus:hidden">
          <Kbd>/</Kbd>
        </span>
      )}
      <InputClear
        aria-label="Hapus pencarian"
        className="absolute right-1.5 flex size-6 cursor-default items-center justify-center rounded-full text-subtle outline-none hover:bg-tint hover:text-text focus-visible:outline-2 focus-visible:outline-brand max-md:right-2 max-md:size-7"
      >
        <XIcon className="size-3.5" />
      </InputClear>
    </InputGroup>
  );
}

const MENU_ROW = "flex h-8 cursor-default items-center gap-2 rounded-lg px-2 text-sm outline-none data-highlighted:bg-tint";
const MENU_LABEL = "px-2 pt-1.5 pb-1 text-xs font-medium text-subtle";
// A quiet pill that names what it sets: an icon, then the current choice.
const TOOL = buttonClass("ghost", "md", "h-7 gap-1.5 px-2.5 text-label data-open:bg-tint data-open:text-text [&_svg]:text-subtle max-md:h-9");

function Check() {
  return (
    <MenuItemIndicator>
      <CheckIcon className="size-3.5 text-subtle" />
    </MenuItemIndicator>
  );
}

function SortMenu({ view, go }: { view: ListView; go: (next: Partial<ListView>) => void }) {
  const sorts = SORTS[view.tab];
  if (!sorts) return null;
  const current = sorts.find((o) => o.id === (view.sort ?? DEFAULT_SORT[view.tab])) ?? sorts[0]!;
  return (
    <Menu>
      <MenuTrigger aria-label={`Urutkan: ${current.short}`} className={TOOL}>
        <ArrowsDownUpIcon />
        <span aria-hidden="true">{current.short}</span>
      </MenuTrigger>
      <MenuPopup align="end" className="w-56">
        <MenuRadioGroup value={current.id} onValueChange={(v) => go({ sort: v === DEFAULT_SORT[view.tab] ? null : (v as string) })}>
          <MenuGroupLabel className={MENU_LABEL}>Urutkan</MenuGroupLabel>
          {sorts.map((o) => (
            <MenuRadioItem key={o.id} value={o.id} closeOnSelect className={MENU_ROW}>
              <span className="flex-1">{o.label}</span>
              <Check />
            </MenuRadioItem>
          ))}
        </MenuRadioGroup>
      </MenuPopup>
    </Menu>
  );
}

function FilterMenu({ view, go }: { view: ListView; go: (next: Partial<ListView>) => void }) {
  const active = (view.kind ? 1 : 0) + (view.late ? 1 : 0);
  return (
    <Menu>
      <MenuTrigger aria-label={active > 0 ? `Filter, ${active} aktif` : "Filter"} className={clsx(TOOL, active > 0 && "text-text")}>
        <FunnelSimpleIcon className={clsx(active > 0 && "text-strong!")} />
        <span aria-hidden="true">Filter</span>
        {active > 0 && (
          <span aria-hidden="true" className="flex h-4 min-w-4 items-center justify-center rounded-full bg-brand px-1 text-2xs font-semibold text-on-brand tabular-nums">
            {active}
          </span>
        )}
      </MenuTrigger>
      <MenuPopup align="end" className="w-56">
        {view.tab === "unanswered" ? (
          <MenuCheckboxItem value="late" checked={view.late} onCheckedChange={(c) => go({ late: c })} closeOnSelect className={MENU_ROW}>
            <span className="flex-1">Menunggu lebih dari 2 jam</span>
            <Check />
          </MenuCheckboxItem>
        ) : (
          <MenuRadioGroup value={view.kind ?? "any"} onValueChange={(v) => go({ kind: v === "any" ? null : (v as "dm" | "group") })}>
            <MenuGroupLabel className={MENU_LABEL}>Jenis</MenuGroupLabel>
            {KINDS.map((o) => (
              <MenuRadioItem key={o.id} value={o.id} closeOnSelect className={MENU_ROW}>
                <span className="flex-1">{o.label}</span>
                <Check />
              </MenuRadioItem>
            ))}
          </MenuRadioGroup>
        )}
        {active > 0 && (
          <>
            <MenuLine />
            <MenuItem onSelect={() => go({ kind: null, late: false })} className={clsx(MENU_ROW, "text-label [&_svg]:size-4 [&_svg]:text-subtle")}>
              <XIcon />
              Hapus filter
            </MenuItem>
          </>
        )}
      </MenuPopup>
    </Menu>
  );
}

/** The active filters as chips, each with a way out. The sort shows on its own button instead. */
function FilterChips({ view, go }: { view: ListView; go: (next: Partial<ListView>) => void }) {
  const chips = [
    view.kind && { id: "kind", label: KINDS.find((o) => o.id === view.kind)?.label, clear: { kind: null } },
    view.late && { id: "late", label: "Menunggu > 2 jam", clear: { late: false } },
  ].filter(Boolean) as Array<{ id: string; label: string; clear: Partial<ListView> }>;
  if (chips.length === 0) return null;
  return (
    <ul aria-label="Filter aktif" className="flex flex-wrap gap-1.5 px-3 pt-3 max-md:px-4">
      {chips.map((c) => (
        <li key={c.id}>
          <Button size="sm" aria-label={`Hapus ${c.label}`} onClick={() => go(c.clear)} className="pr-1.5 pl-2.5">
            {c.label}
            <XIcon className="size-3! text-subtle" />
          </Button>
        </li>
      ))}
    </ul>
  );
}

// The line between the list and the thread. Its hit area is wider than the line; it lights up on hover (after a beat, so passing over doesn't flash), drag and focus.
const SPLIT =
  "relative z-10 w-px bg-hairline outline-none transition-colors duration-150 data-hovering:bg-brand data-hovering:delay-150 data-dragging:bg-brand data-dragging:delay-0 focus-visible:bg-brand focus-visible:outline-2 focus-visible:outline-brand data-disabled:pointer-events-none motion-reduce:transition-none";

export function InboxView({
  account,
  chatId,
  params,
  onChanged,
}: {
  account: Account;
  chatId: number | null;
  params: URLSearchParams;
  onChanged: () => void;
}) {
  const tz = account.policy.timezone;
  useEffect(() => {
    const idle = window.requestIdleCallback ?? ((f: () => void) => window.setTimeout(f, 300));
    idle(() => warmCode("chat"));
  }, []);
  const view = readListView(params);
  const { tab } = view;
  const q = (params.get("q") ?? "").trim().slice(0, 200);
  const around = Number(params.get("around")) || null;
  const counts = account.counts;
  const back = q ? { q } : listQuery(view);
  const go = (next: Partial<ListView>) => navigate(href(account.id, "", listQuery({ ...view, ...next })), { replace: true });
  const wide = useMediaQuery("(min-width: 768px)");
  const [split] = useState(createResizableController);
  const listWidth = useFixedWidth(split, "inbox-list", wide);

  // J and K walk the list, as in Linear.
  const order = useRef<Chat[]>([]);
  const setOrder = useCallback((chats: Chat[]) => void (order.current = chats), []);
  const openId = useRef(chatId);
  openId.current = chatId;
  const open = (id: number) => navigate(href(account.id, `chat/${id}`, back));
  const step = (dir: 1 | -1) => {
    if (q) return;
    const list = order.current;
    const at = list.findIndex((c) => c.id === openId.current);
    const next = at < 0 ? list[dir > 0 ? 0 : list.length - 1] : list[at + dir];
    if (next) open(next.id);
  };
  const noMenu = () => !q && !document.activeElement?.closest('[role="menu"]');
  useShortcut("j", () => step(1), { when: noMenu, description: "Chat berikutnya" });
  useShortcut("k", () => step(-1), { when: noMenu, description: "Chat sebelumnya" });
  // Warm the neighbours of the open chat, so J and K land on a painted thread.
  useEffect(() => {
    const list = order.current;
    const at = list.findIndex((c) => c.id === chatId);
    if (at < 0) return;
    for (const c of [list[at + 1], list[at - 1]]) if (c) prefetch(threadPath(account.id, c.id), 30_000);
  }, [chatId, account.id]);

  // A number waiting for its phone can't send; the list says so once, with the way out.
  const parked = account.health.socket === "parked";

  const list = (
    <section aria-label="Daftar chat" className="flex min-h-0 w-full flex-col">
      <PageHeader title="Inbox" icon={<TrayIcon />}>
        {!q && (
          <>
            <SortMenu view={view} go={go} />
            <FilterMenu view={view} go={go} />
          </>
        )}
      </PageHeader>
      <div className="flex shrink-0 flex-col gap-2.5 px-3 pt-3 max-md:px-4 max-md:pt-2">
        {parked && <ParkedNote account={account} />}
        <SearchBox account={account.id} q={q} />
        {!q && (
          <Tabs value={tab} onValueChange={(v) => v && navigate(href(account.id, "", listQuery({ tab: v as Tab, sort: null, kind: view.kind, late: false })))}>
            {/* A segmented control, not line tabs: these filter one list, and a second rule under the header's would stack two lines. */}
            <TabsList aria-label="Saring chat" className="@container/tabs relative flex h-9 items-center rounded-full bg-recessed p-[3px] max-md:h-10">
              <TabsIndicator className="absolute top-[3px] bottom-[3px] left-0 w-(--active-tab-width) translate-x-(--active-tab-left) rounded-full bg-surface shadow-[0_0_0_1px_var(--line),var(--shadow-card)] transition-[translate,width] duration-200 ease-out motion-reduce:transition-none dark:bg-fill" />
              {TABS.map((t) => {
                const n = t.id === "unanswered" ? counts?.unanswered : undefined;
                return (
                  <TabsTab
                    key={t.id}
                    value={t.id}
                    className="group/tab relative flex h-full shrink-0 grow cursor-default items-center justify-center gap-1.5 rounded-full px-3 text-sm font-medium whitespace-nowrap text-subtle outline-none hover:text-text focus-visible:outline-2 focus-visible:outline-brand aria-selected:text-strong max-md:px-2.5"
                  >
                    {t.label}
                    {/* On the narrowest phones the counts leave the track but stay in the tab's name. */}
                    {n != null && n > 0 && <span className="text-xs text-subtle tabular-nums group-aria-selected/tab:text-label @max-[21.25rem]/tabs:sr-only">{compact(n)}</span>}
                  </TabsTab>
                );
              })}
            </TabsList>
            {TABS.map((t) => (
              <TabsPanel key={t.id} value={t.id} className="hidden" />
            ))}
          </Tabs>
        )}
      </div>
      {!q && <FilterChips view={view} go={go} />}
      <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain">
        {q.length >= 1 ? (
          <SearchResults account={account.id} tz={tz} q={q} activeId={chatId} />
        ) : (
          <ChatList key={chatsPath(account.id, view)} account={account.id} tz={tz} view={view} activeId={chatId} onChats={setOrder} onStep={step} />
        )}
      </div>
    </section>
  );
  const thread = (
    <section aria-label="Chat" className="flex min-h-0 min-w-0 flex-1 flex-col">
      {chatId != null ? (
        <PageBoundary key={chatId}>
        <Suspense fallback={<ThreadLoading />}>
        <ThreadView
          key={`${chatId}:${around ?? ""}`}
          account={account.id}
          tz={tz}
          chatId={chatId}
          around={around}
          backHref={href(account.id, "", back)}
          newestHref={href(account.id, `chat/${chatId}`, back)}
          onChanged={() => {
            onChanged();
            window.dispatchEvent(new Event("wa-hub:changed"));
          }}
          canSend={account.policy.send === true && account.scopes.includes("send")}
          paused={parked ? "Perlu ditautkan, pesan belum bisa dikirim" : null}
          advisor={account.policy.advisor === true}
        />
        </Suspense>
        </PageBoundary>
      ) : (
        <div className="flex flex-1 flex-col items-center justify-center gap-4 px-6 text-center">
          <span aria-hidden="true" className="flex size-14 items-center justify-center rounded-2xl bg-surface text-label card-edge dark:bg-tint">
            <TrayIcon className="size-6" />
          </span>
          <p className="text-sm text-label">Pilih chat untuk membaca</p>
          <p className="-mt-1 flex items-center gap-1.5 text-xs text-subtle max-md:hidden">
            <Kbd>J</Kbd>
            <Kbd>K</Kbd>
            pindah chat
          </p>
        </div>
      )}
    </section>
  );

  // Drag the line between the list and the thread to resize it; the width is kept for the next visit. Below md the same tree
  // shows one pane at a time (so nothing remounts when the window crosses it), and the line is off.
  return (
    <Resizable aria-label="Tata letak inbox" autoSaveId="wa-hub:inbox" controller={split} disabled={!wide} onLayoutCommit={listWidth.remember} className="min-h-0 min-w-0 flex-1">
      <ResizablePanel
        id="inbox-list"
        defaultSize="352px"
        minSize="280px"
        maxSize="560px"
        className={clsx("flex min-h-0 min-w-0 max-md:grow! max-md:basis-full!", chatId != null && "max-md:hidden")}
      >
        {list}
      </ResizablePanel>
      <ResizableHandle aria-label="Ubah lebar daftar chat" className={clsx(SPLIT, "max-md:hidden")} />
      <ResizablePanel id="inbox-thread" minSize="360px" className={clsx("flex min-h-0 min-w-0 max-md:grow! max-md:basis-full!", chatId == null && "max-md:hidden")}>
        {thread}
      </ResizablePanel>
    </Resizable>
  );
}

function ParkedNote({ account }: { account: Account }) {
  const { addNumber } = useContext(ShellContext);
  return (
    <div role="status" className="flex items-center gap-3 rounded-xl bg-warn-tint py-2 pr-2 pl-3 text-[13px] text-warn-text">
      <WarningCircleIcon aria-hidden="true" className="size-4 shrink-0" />
      <span className="min-w-0 flex-1">Perlu ditautkan, pesan belum bisa dikirim</span>
      <Button size="sm" onClick={() => addNumber(account)}>
        <LinkIcon />
        Tautkan
      </Button>
    </div>
  );
}
