import { Input as BaseInput, InputClear, InputGroup } from "@ui-sdk/react/input";
import { Listbox, ListboxItem } from "@ui-sdk/react/listbox";
import { Tabs, TabsIndicator, TabsList, TabsPanel, TabsTab } from "@ui-sdk/react/tabs";
import { BellSlashIcon, ChatsCircleIcon, ChecksIcon, MagnifyingGlassIcon, SealCheckIcon, WarningCircleIcon, XIcon } from "@phosphor-icons/react";
import { clsx } from "clsx";
import { useCallback, useEffect, useRef, useState, type CSSProperties } from "react";
import { ThreadView } from "../components/thread.tsx";
import { isSnoozed } from "../components/triage.tsx";
import { api, useResource } from "../lib/api.ts";
import { chatName, compact, LATE_MS, listTime, previewBody, snippetParts, waitingFor } from "../lib/format.ts";
import { href, navigate } from "../lib/router.ts";
import type { Account, Chat, ChatPage, SearchResult, Tab } from "../lib/types.ts";
import { Button } from "../ui/button.tsx";
import { ChatAvatar, Empty, Skeleton } from "../ui/misc.tsx";

const TABS: Array<{ id: Tab; label: string }> = [
  { id: "unanswered", label: "Belum dibalas" },
  { id: "all", label: "Semua" },
  { id: "snoozed", label: "Ditunda" },
];

const STAGGER = [0, 30, 55, 75, 90, 100];

const ROW = "flex min-h-[68px] cursor-default items-center gap-3 px-4 outline-none data-highlighted:bg-tint hover:bg-tint data-selected:bg-recessed";

function ChatRow({ account, chat, now, tz, tab, i }: { account: string; chat: Chat; now: number; tz: string; tab: Tab; i?: number }) {
  const p = chat.lastPreview;
  const snoozed = isSnoozed(chat, now);
  const waiting = chat.needsReply && chat.unansweredCount > 0 && !snoozed && chat.state !== "done";
  const late = waiting && chat.awaitingSince != null && now - chat.awaitingSince > LATE_MS;
  const sender = p && chat.kind === "group" && p.direction === "in" && p.type !== "system" && p.senderName ? `${p.senderName}: ` : "";
  const name = chatName(chat);
  const right =
    tab === "unanswered" && chat.awaitingSince
      ? waitingFor(chat.awaitingSince, now)
      : tab === "snoozed" && chat.snoozedUntil
        ? listTime(chat.snoozedUntil, now, tz)
        : chat.lastMessageAt
          ? listTime(chat.lastMessageAt, now, tz)
          : "";
  return (
    <ListboxItem value={String(chat.id)} label={name} className={clsx(ROW, i != null && "list-enter")} style={i != null ? ({ "--delay": `${STAGGER[Math.min(i, STAGGER.length - 1)]}ms` } as CSSProperties) : undefined}>
      <ChatAvatar account={account} chat={chat} />
      <span className="flex min-w-0 flex-1 flex-col gap-0.5 py-3">
        <span className="flex items-baseline gap-2">
          <span className={clsx("min-w-0 flex-1 truncate text-sm text-strong", waiting ? "font-semibold" : "font-medium")}>{name}</span>
          <span className="sr-only">, </span>
          <span className={clsx("shrink-0 text-xs tabular-nums", late ? "font-medium text-warn-text" : waiting ? "font-medium text-text" : "text-subtle")}>
            {right}
          </span>
        </span>
        <span className="sr-only">, </span>
        <span className="flex items-center gap-1.5 text-[13px] text-label">
          {p?.direction === "out" && p.type !== "system" && (
            <>
              <ChecksIcon aria-hidden="true" className="size-4 shrink-0 text-subtle" />
              <span className="sr-only">Kamu: </span>
            </>
          )}
          <span className="min-w-0 flex-1 truncate">
            {sender}
            {previewBody(p) || " "}
          </span>
          {snoozed && tab !== "snoozed" && (
            <>
              <BellSlashIcon aria-hidden="true" className="size-3.5 shrink-0 text-subtle" />
              <span className="sr-only">, ditunda</span>
            </>
          )}
          {waiting && (
            <>
              <span className="sr-only">, </span>
              <span className="flex h-[18px] min-w-[18px] shrink-0 items-center justify-center rounded-full bg-strong px-1.5 text-[11px] font-semibold text-canvas tabular-nums">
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
    <div aria-busy="true" aria-label="Memuat chat" className="flex flex-col">
      {["w-32", "w-24", "w-40", "w-28", "w-36", "w-20"].map((w) => (
        <span key={w} className="flex h-[68px] items-center gap-3 px-4">
          <span className="skeleton block size-10 shrink-0 rounded-full" />
          <span className="flex flex-1 flex-col gap-2.5">
            <Skeleton className={w} />
            <Skeleton className="w-4/5" />
          </span>
        </span>
      ))}
    </div>
  );
}

function ChatList({ account, tz, tab, activeId }: { account: string; tz: string; tab: Tab; activeId: number | null }) {
  const [chats, setChats] = useState<Chat[] | null>(null);
  const [cursor, setCursor] = useState<string | null>(null);
  const [now, setNow] = useState(Date.now());
  const [state, setState] = useState<"idle" | "loading" | "error">("loading");
  const [error, setError] = useState("");
  const pages = useRef(1);
  const end = useRef<HTMLDivElement>(null);

  const loadFirst = useCallback(async () => {
    try {
      const page = await api<ChatPage>(`/accounts/${account}/chats?tab=${tab}&limit=50`);
      setChats(page.chats);
      setCursor(page.nextCursor);
      setNow(page.now);
      pages.current = 1;
      setState("idle");
    } catch (e) {
      setError((e as Error).message);
      setState("error");
    }
  }, [account, tab]);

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
      const page = await api<ChatPage>(`/accounts/${account}/chats?tab=${tab}&limit=50&cursor=${encodeURIComponent(cursor)}`);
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
  }, [account, tab, cursor, state]);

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
    if (tab === "unanswered") return <Empty icon={<SealCheckIcon />}>Semua chat sudah dibalas</Empty>;
    if (tab === "snoozed") return <Empty icon={<BellSlashIcon />}>Tidak ada chat yang ditunda</Empty>;
    return <Empty icon={<ChatsCircleIcon />}>Belum ada chat</Empty>;
  }
  const label = TABS.find((t) => t.id === tab)!.label;
  return (
    <>
      <Listbox
        aria-label={`Chat ${label.toLowerCase()}`}
        activation="manual"
        value={activeId != null ? String(activeId) : null}
        onValueChange={(v) => v && navigate(href(account, `chat/${v}`, { tab: tab === "unanswered" ? null : tab }))}
        className="flex flex-col outline-none"
      >
        {chats.map((c, i) => (
          <ChatRow key={c.id} account={account} chat={c} now={now} tz={tz} tab={tab} i={i} />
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
    </>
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
    <div className="flex flex-col pb-4">
      {chats.length > 0 && (
        <>
          <h2 id="hasil-chat" className="px-4 pt-4 pb-1.5 text-xs font-medium text-subtle">
            Chat
          </h2>
          <Listbox
            aria-labelledby="hasil-chat"
            activation="manual"
            value={activeId != null ? String(activeId) : null}
            onValueChange={(v) => v && navigate(href(account, `chat/${v}`, { q }))}
            className="flex flex-col outline-none"
          >
            {chats.map((c) => (
              <ChatRow key={c.id} account={account} chat={c} now={now} tz={tz} tab="all" />
            ))}
          </Listbox>
        </>
      )}
      {messages.length > 0 && (
        <>
          <h2 id="hasil-pesan" className="px-4 pt-4 pb-1.5 text-xs font-medium text-subtle">
            Pesan
          </h2>
          <Listbox
            aria-labelledby="hasil-pesan"
            activation="manual"
            onValueChange={(v) => {
              const hit = messages.find((m) => String(m.id) === v);
              if (hit) navigate(href(account, `chat/${hit.chatId}`, { around: hit.id, q }));
            }}
            className="flex flex-col outline-none"
          >
            {messages.map((m) => {
              const name = m.chat ? chatName(m.chat) : "Chat";
              return (
                <ListboxItem
                  key={m.id}
                  value={String(m.id)}
                  label={name}
                  className="flex cursor-default flex-col gap-1 px-4 py-3 outline-none hover:bg-tint data-highlighted:bg-tint"
                >
                  <span className="flex items-baseline gap-2">
                    <span className="min-w-0 flex-1 truncate text-sm font-medium text-strong">{name}</span>
                    <span className="sr-only">, </span>
                    <span className="shrink-0 text-xs text-subtle tabular-nums">{listTime(m.sentAt, now, tz)}</span>
                  </span>
                  <span className="sr-only">, </span>
                  <span className="flex items-start gap-1.5 text-[13px] text-label">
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
  useEffect(() => setText(q), [q]);
  useEffect(() => {
    if (text.trim() === q) return;
    const t = setTimeout(() => navigate(href(account, "", { q: text.trim() }), { replace: true }), 250);
    return () => clearTimeout(t);
  }, [text, q, account]);
  return (
    <InputGroup className="relative flex items-center">
      <MagnifyingGlassIcon aria-hidden="true" className="pointer-events-none absolute left-2.5 size-4 text-subtle" />
      <BaseInput
        type="search"
        aria-label="Cari chat atau pesan"
        placeholder="Cari chat atau pesan…"
        value={text}
        onValueChange={setText}
        onKeyDown={(e) => e.key === "Escape" && setText("")}
        className="h-9 w-full rounded-lg bg-control pr-9 pl-8 text-sm text-text ring-edge outline-none placeholder:text-placeholder focus-visible:outline-2 focus-visible:outline-brand max-md:text-base [&::-webkit-search-cancel-button]:hidden"
      />
      <InputClear
        aria-label="Hapus pencarian"
        className="absolute right-1 flex size-7 cursor-default items-center justify-center rounded-md text-subtle outline-none hover:bg-tint hover:text-text focus-visible:outline-2 focus-visible:outline-brand"
      >
        <XIcon className="size-3.5" />
      </InputClear>
    </InputGroup>
  );
}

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
  const raw = params.get("tab");
  const tab: Tab = raw === "all" || raw === "snoozed" ? raw : "unanswered";
  const q = (params.get("q") ?? "").trim().slice(0, 200);
  const around = Number(params.get("around")) || null;
  const counts = account.counts;
  const listQuery = { tab: tab === "unanswered" ? null : tab, q: q || null };

  return (
    <div className="flex min-h-0 flex-1">
      <section
        aria-label="Daftar chat"
        className={clsx("flex min-h-0 w-full flex-col border-line md:w-[22rem] md:shrink-0 md:border-r xl:w-[24rem]", chatId != null && "max-md:hidden")}
      >
        <div className="flex shrink-0 flex-col gap-1 px-3 pt-3">
          <SearchBox account={account.id} q={q} />
          {!q && (
            <Tabs value={tab} onValueChange={(v) => v && navigate(href(account.id, "", { tab: v === "unanswered" ? null : (v as string) }))}>
              <TabsList aria-label="Saring chat" className="relative -mx-3 mt-1 flex gap-4 border-b border-hairline px-4">
                {TABS.map((t) => {
                  const n = t.id === "unanswered" ? counts?.unanswered : t.id === "snoozed" ? counts?.snoozed : undefined;
                  return (
                    <TabsTab
                      key={t.id}
                      value={t.id}
                      className="flex h-11 cursor-default items-center gap-1.5 text-[13px] font-medium whitespace-nowrap text-subtle outline-none hover:text-text focus-visible:outline-2 focus-visible:outline-brand data-selected:text-strong"
                    >
                      {t.label}
                      {n != null && n > 0 && <span className="text-xs text-subtle tabular-nums">{compact(n)}</span>}
                    </TabsTab>
                  );
                })}
                <TabsIndicator className="absolute bottom-[-1px] left-0 h-0.5 w-(--active-tab-width) translate-x-(--active-tab-left) rounded-full bg-strong transition-[translate,width] duration-200 ease-[cubic-bezier(.4,0,.2,1)] motion-reduce:transition-none" />
              </TabsList>
              {TABS.map((t) => (
                <TabsPanel key={t.id} value={t.id} className="hidden" />
              ))}
            </Tabs>
          )}
        </div>
        <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain">
          {q.length >= 1 ? (
            <SearchResults account={account.id} tz={tz} q={q} activeId={chatId} />
          ) : (
            <ChatList key={tab} account={account.id} tz={tz} tab={tab} activeId={chatId} />
          )}
        </div>
      </section>
      <section aria-label="Chat" className={clsx("min-h-0 min-w-0 flex-1 flex-col", chatId == null ? "hidden md:flex" : "flex")}>
        {chatId != null ? (
          <ThreadView
            key={`${chatId}:${around ?? ""}`}
            account={account.id}
            tz={tz}
            chatId={chatId}
            around={around}
            backHref={href(account.id, "", listQuery)}
            newestHref={href(account.id, `chat/${chatId}`, listQuery)}
            onChanged={() => {
              onChanged();
              window.dispatchEvent(new Event("wa-hub:changed"));
            }}
          />
        ) : (
          <div className="flex flex-1 items-center justify-center">
            <Empty icon={<ChatsCircleIcon />}>Pilih chat untuk membaca</Empty>
          </div>
        )}
      </section>
    </div>
  );
}
