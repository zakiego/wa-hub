import { Button as BaseButton } from "@ui-sdk/react/button";
import { ArrowDownIcon, ArrowLeftIcon, InfoIcon, LockSimpleIcon, WarningCircleIcon, WhatsappLogoIcon } from "@phosphor-icons/react";
import { clsx } from "clsx";
import { Fragment, useCallback, useEffect, useLayoutEffect, useRef, useState } from "react";
import { api, useResource } from "../lib/api.ts";
import { THREAD_PAGE, threadPath } from "../lib/paths.ts";
import { chatName, dayLabel, dayOf, waMe, waNumber } from "../lib/format.ts";
import { linkClick, navigate } from "../lib/router.ts";
import type { Chat, ChatEvent, ExternalRef, Media, Message, Thread as ThreadData } from "../lib/types.ts";
import { Button, IconButton } from "../ui/button.tsx";
import { ChatAvatar, Empty, Skeleton } from "../ui/misc.tsx";
import { ChatInfo } from "./info.tsx";
import { Spinner } from "./media.tsx";
import { Bubble, SystemLine } from "./message.tsx";
import { TriageActions } from "./triage.tsx";

const PAGE = THREAD_PAGE;

const SKELETON = [
  { w: "56%", out: false },
  { w: "40%", out: false },
  { w: "48%", out: true },
  { w: "64%", out: false },
  { w: "32%", out: true },
];

function ThreadSkeleton() {
  return (
    <div aria-busy="true" aria-label="Memuat pesan" className="mx-auto flex max-w-3xl flex-col justify-end gap-3 pt-10">
      {SKELETON.map((b) => (
        <span key={b.w} className={clsx("flex", b.out ? "justify-end" : "justify-start")}>
          <span className="skeleton block h-9 rounded-2xl" style={{ width: b.w }} />
        </span>
      ))}
    </div>
  );
}

export function ThreadView({
  account,
  tz,
  chatId,
  around,
  backHref,
  newestHref,
  onChanged,
}: {
  account: string;
  tz: string;
  chatId: number;
  around: number | null;
  backHref: string;
  newestHref: string;
  onChanged: () => void;
}) {
  const first = useResource<ThreadData>(threadPath(account, chatId, around));
  const [chat, setChat] = useState<Chat | null>(null);
  const [messages, setMessages] = useState<Message[]>([]);
  const [events, setEvents] = useState<ChatEvent[]>([]);
  const [refs, setRefs] = useState<ExternalRef[]>([]);
  const [hasOlder, setHasOlder] = useState(false);
  const [hasNewer, setHasNewer] = useState(false);
  const [older, setOlder] = useState<"idle" | "loading" | "error">("idle");
  const [atBottom, setAtBottom] = useState(true);
  const [info, setInfo] = useState(false);
  const [now, setNow] = useState(() => Date.now());
  const scroller = useRef<HTMLDivElement>(null);
  const top = useRef<HTMLDivElement>(null);
  const keep = useRef<number | null>(null);
  const landed = useRef(false);

  // The first answer (often from cache) sets the thread; a fresher one merges in, so
  // older pages already loaded and the scroll position stay put.
  const applied = useRef(false);
  const shown = useRef(messages);
  shown.current = messages;
  useEffect(() => {
    const d = first.data;
    if (!d) return;
    setChat(d.chat);
    setEvents(d.events);
    setRefs(d.refs);
    setNow(d.now);
    const seen = new Set(shown.current.map((m) => m.id));
    // Merge only when the pages overlap; a cached page from long ago would leave a hole.
    if (applied.current && d.messages.some((m) => seen.has(m.id))) {
      setMessages((have) => {
        const byId = new Map(have.map((m) => [m.id, m]));
        for (const m of d.messages) byId.set(m.id, m);
        return [...byId.values()].sort((a, b) => a.sentAt - b.sentAt || a.id - b.id);
      });
      return;
    }
    applied.current = true;
    setMessages(d.messages);
    setHasOlder(d.hasOlder);
    setHasNewer(d.hasNewer);
    landed.current = false;
  }, [first.data]);

  // Open at the newest message, or centred on a search hit.
  useLayoutEffect(() => {
    const box = scroller.current;
    if (!box || landed.current || messages.length === 0) return;
    landed.current = true;
    const target = around ? document.getElementById(`m${around}`) : null;
    if (target) target.scrollIntoView({ block: "center" });
    else box.scrollTop = box.scrollHeight;
  }, [messages, around]);

  useLayoutEffect(() => {
    const box = scroller.current;
    if (box && keep.current != null) {
      box.scrollTop += box.scrollHeight - keep.current;
      keep.current = null;
    }
  }, [messages]);

  const loadOlder = useCallback(async () => {
    const oldest = messages[0];
    if (!hasOlder || !oldest || older === "loading") return;
    setOlder("loading");
    try {
      const page = await api<ThreadData>(`/accounts/${account}/chats/${chatId}?limit=${PAGE}&before=${oldest.id}`);
      keep.current = scroller.current?.scrollHeight ?? null;
      setMessages((have) => {
        const seen = new Set(have.map((m) => m.id));
        return [...page.messages.filter((m) => !seen.has(m.id)), ...have];
      });
      setHasOlder(page.hasOlder);
      setOlder("idle");
    } catch {
      setOlder("error");
    }
  }, [account, chatId, hasOlder, messages, older]);

  useEffect(() => {
    const el = top.current;
    if (!el || !scroller.current || !hasOlder || older !== "idle") return;
    const io = new IntersectionObserver((entries) => entries.some((e) => e.isIntersecting) && void loadOlder(), {
      root: scroller.current,
      rootMargin: "400px 0px 0px 0px",
    });
    io.observe(el);
    return () => io.disconnect();
  }, [hasOlder, older, loadOlder]);

  // New messages land while the chat is open: check the newest page now and then.
  useEffect(() => {
    if (hasNewer || !chat) return;
    const t = setInterval(async () => {
      if (document.visibilityState !== "visible") return;
      try {
        const page = await api<ThreadData>(`/accounts/${account}/chats/${chatId}?limit=20`);
        setChat(page.chat);
        setNow(page.now);
        setMessages((have) => {
          const byId = new Map(have.map((m) => [m.id, m]));
          let added = false;
          for (const m of page.messages) {
            if (!byId.has(m.id)) added = true;
            byId.set(m.id, m);
          }
          if (!added) return have.map((m) => byId.get(m.id) ?? m);
          return [...byId.values()].sort((a, b) => a.sentAt - b.sentAt || a.id - b.id);
        });
      } catch {
        // The next tick tries again; the banner is for the first load.
      }
    }, 30_000);
    return () => clearInterval(t);
  }, [account, chatId, chat, hasNewer]);

  useLayoutEffect(() => {
    const box = scroller.current;
    if (box && atBottom && landed.current && !hasNewer) box.scrollTop = box.scrollHeight;
    // Only a new tail should pull the view down, not older pages above.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [messages.at(-1)?.id]);

  const onMedia = useCallback((messageId: number, media: Media) => {
    setMessages((have) => have.map((m) => (m.id === messageId ? { ...m, media } : m)));
  }, []);

  if (first.error && !chat) {
    return (
      <div className="flex flex-1 flex-col">
        <Empty icon={<WarningCircleIcon />} action={<Button onClick={() => first.reload()}>Coba lagi</Button>}>
          {first.error.status === 404 ? "Chat ini tidak ada" : first.error.message}
        </Empty>
      </div>
    );
  }

  const name = chat ? chatName(chat) : "";
  const number = chat?.kind === "dm" ? waNumber(chat.waId) : null;
  const sub = chat?.kind === "group" ? "Grup" : name === number ? (chat?.profileName ?? "") : (number ?? "");
  const link = chat?.kind === "dm" ? waMe(chat.waId) : null;

  let lastDay = -1;
  let prev: Message | null = null;
  return (
    <div className="relative flex min-h-0 flex-1 flex-col bg-canvas">
      <header className="flex h-[52px] shrink-0 items-center gap-2 border-b border-hairline bg-surface px-2 pt-[env(safe-area-inset-top)] md:px-4">
        <IconButton aria-label="Kembali ke daftar chat" className="md:hidden" render={<a href={backHref} />} onClick={linkClick}>
          <ArrowLeftIcon />
        </IconButton>
        {chat ? (
          <BaseButton
            onClick={() => setInfo(true)}
            aria-label={`Info ${name}`}
            className="flex min-w-0 flex-1 cursor-default items-center gap-3 rounded-lg py-1 pr-2 text-left outline-none focus-visible:outline-2 focus-visible:outline-brand"
          >
            <ChatAvatar account={account} chat={chat} size={32} />
            <span className="flex min-w-0 flex-col">
              <span className="truncate text-sm font-semibold text-strong">{name}</span>
              {(sub || refs.length > 0) && (
                <span className="truncate text-xs text-subtle tabular-nums">
                  {[sub, ...refs.map((r) => `${r.system} ${r.ref}`)].filter(Boolean).join(" · ")}
                </span>
              )}
            </span>
          </BaseButton>
        ) : (
          <span className="flex flex-1 items-center gap-3">
            <span className="skeleton block size-8 rounded-full" />
            <Skeleton className="w-32" />
          </span>
        )}
        {chat && (
          <div className="flex shrink-0 items-center gap-2">
            <TriageActions
              account={account}
              chat={chat}
              tz={tz}
              onChat={(c) => {
                setChat(c);
                onChanged();
                void api<ThreadData>(`/accounts/${account}/chats/${chatId}?limit=1`).then((d) => setEvents(d.events), () => {});
              }}
            />
            <IconButton aria-label="Info chat" className="max-sm:hidden" onClick={() => setInfo(true)}>
              <InfoIcon />
            </IconButton>
          </div>
        )}
      </header>

      <div
        ref={scroller}
        onScroll={(e) => {
          const b = e.currentTarget;
          setAtBottom(b.scrollHeight - b.scrollTop - b.clientHeight < 120);
        }}
        className="min-h-0 flex-1 overflow-y-auto overscroll-contain px-3 pb-6 md:px-8"
      >
        {!chat ? (
          <ThreadSkeleton />
        ) : (
          <div role="log" aria-label={`Pesan dengan ${name}`} className="mx-auto flex min-h-full max-w-3xl flex-col justify-end">
            <div ref={top} className="mb-auto flex min-h-12 items-center justify-center pt-3">
              {older === "loading" && <Spinner label="Memuat pesan lama" />}
              {older === "error" && (
                <Button size="sm" onClick={() => setOlder("idle")}>
                  Gagal memuat. Coba lagi
                </Button>
              )}
              {!hasOlder && messages.length > 0 && <p className="text-xs text-subtle">Awal percakapan yang tersimpan</p>}
            </div>
            {messages.length === 0 && <p className="py-10 text-center text-sm text-label">Belum ada pesan</p>}
            {messages.map((m) => {
              const day = dayOf(m.sentAt, tz);
              const header = day !== lastDay;
              lastDay = day;
              const firstInRun =
                header || !prev || prev.direction !== m.direction || prev.type === "system" || (chat.kind === "group" && prev.senderJid !== m.senderJid) || m.sentAt - prev.sentAt > 10 * 60_000;
              prev = m;
              return (
                <Fragment key={m.id}>
                  {header && (
                    <p className="sticky top-2 z-10 mx-auto my-3 w-fit rounded-full bg-surface px-3 py-1 text-xs font-medium text-label shadow-[0_0_0_1px_var(--line),var(--shadow-xs)]">
                      {dayLabel(m.sentAt, now, tz)}
                    </p>
                  )}
                  {m.type === "system" ? (
                    <SystemLine m={m} />
                  ) : (
                    <Bubble m={m} account={account} chatId={chatId} tz={tz} group={chat.kind === "group"} first={firstInRun} theirName={name} target={m.id === around} onMedia={onMedia} />
                  )}
                </Fragment>
              );
            })}
          </div>
        )}
      </div>

      {chat && (!atBottom || hasNewer) && (
        <IconButton
          variant="secondary"
          aria-label="Ke pesan terbaru"
          className="fade-in absolute right-4 bottom-[4.5rem] z-20 size-9 rounded-full shadow-lg"
          onClick={() => {
            if (hasNewer) navigate(newestHref, { replace: true });
            else scroller.current?.scrollTo({ top: scroller.current.scrollHeight, behavior: "smooth" });
          }}
        >
          <ArrowDownIcon />
        </IconButton>
      )}

      <footer className="flex min-h-[52px] shrink-0 items-center gap-3 border-t border-hairline bg-surface px-4 py-2 pb-[max(0.5rem,env(safe-area-inset-bottom))]">
        <LockSimpleIcon aria-hidden="true" className="size-4 shrink-0 text-subtle" />
        <p className="min-w-0 flex-1 text-[13px] text-label">Hanya baca</p>
        {link && (
          <Button render={<a href={link} target="_blank" rel="noreferrer noopener" />}>
            <WhatsappLogoIcon aria-hidden="true" />
            <span className="max-sm:hidden">Buka di WhatsApp</span>
            <span className="sm:hidden">Balas</span>
          </Button>
        )}
      </footer>

      {chat && (
        <ChatInfo
          open={info}
          onOpenChange={setInfo}
          account={account}
          chat={chat}
          events={events}
          refs={refs}
          tz={tz}
          now={now}
          onEvents={setEvents}
          onRefs={setRefs}
        />
      )}
    </div>
  );
}
