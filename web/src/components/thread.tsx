import { Button as BaseButton } from "@ui-sdk/react/button";
import { ArrowDownIcon, ArrowLeftIcon, LockSimpleIcon, SidebarSimpleIcon, WarningCircleIcon, WhatsappLogoIcon } from "@phosphor-icons/react";
import { Fragment, useCallback, useEffect, useLayoutEffect, useRef, useState } from "react";
import { api, useResource } from "../lib/api.ts";
import { THREAD_PAGE, threadPath } from "../lib/paths.ts";
import { chatName, dayLabel, dayOf, waMe, waNumber } from "../lib/format.ts";
import { useMediaQuery, useStoredFlag } from "../lib/hooks.ts";
import { linkClick, navigate } from "../lib/router.ts";
import type { Chat, ChatEvent, ExternalRef, Media, Message, Thread as ThreadData } from "../lib/types.ts";
import { Button, IconButton } from "../ui/button.tsx";
import { ChatAvatar, Empty, Skeleton, ThreadSkeleton } from "../ui/misc.tsx";
import { ChatInfo, InfoBody, InfoHeader, infoTitle } from "./info.tsx";
import { Spinner } from "./media.tsx";
import { Bubble, SystemLine } from "./message.tsx";
import { TriageActions } from "./triage.tsx";

const PAGE = THREAD_PAGE;

export function ThreadView({
  account,
  tz,
  chatId,
  around,
  backHref,
  newestHref,
  onChanged,
  onAdvance,
}: {
  account: string;
  tz: string;
  chatId: number;
  around: number | null;
  backHref: string;
  newestHref: string;
  onChanged: () => void;
  /** Called after a keyboard triage takes the chat out of the list, to open the next one. */
  onAdvance?: (from: number) => void;
}) {
  const first = useResource<ThreadData>(threadPath(account, chatId, around));
  // A cached thread (warmed on hover or by J/K) paints on the first frame, without a skeleton in between.
  const [chat, setChat] = useState<Chat | null>(() => first.data?.chat ?? null);
  const [messages, setMessages] = useState<Message[]>(() => first.data?.messages ?? []);
  const [events, setEvents] = useState<ChatEvent[]>(() => first.data?.events ?? []);
  const [refs, setRefs] = useState<ExternalRef[]>(() => first.data?.refs ?? []);
  const [hasOlder, setHasOlder] = useState(() => first.data?.hasOlder ?? false);
  const [hasNewer, setHasNewer] = useState(() => first.data?.hasNewer ?? false);
  const [older, setOlder] = useState<"idle" | "loading" | "error">("idle");
  const [atBottom, setAtBottom] = useState(true);
  const [drawer, setDrawer] = useState(false);
  const wide = useMediaQuery("(min-width: 1440px)");
  // Crossing the breakpoint hands over from the drawer to the docked panel; don't leave a modal open behind it.
  useEffect(() => {
    if (wide) setDrawer(false);
  }, [wide]);
  const [docked, setDocked] = useStoredFlag("wa-hub:info", true);
  const infoOpen = wide ? docked : drawer;
  const toggleInfo = () => (wide ? setDocked(!docked) : setDrawer(!drawer));
  const [now, setNow] = useState(() => first.data?.now ?? Date.now());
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
    // The same page the state started from is already on screen and scrolled into place.
    if (d.messages !== shown.current) landed.current = false;
  }, [first.data]);

  // Opening a chat from the list moves focus into the thread, as in Linear. Left in the list, its
  // typeahead would take J, K, E and H whenever a chat name starts with one.
  const hasChat = chat != null;
  useEffect(() => {
    if (!hasChat) return;
    // After the frame, since the list puts focus back on the chosen row once it handles the press.
    const f = requestAnimationFrame(() => {
      if (document.activeElement?.closest('[role="listbox"]')) scroller.current?.focus({ preventScroll: true });
    });
    return () => cancelAnimationFrame(f);
  }, [hasChat]);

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

  const isGroup = chat?.kind === "group";
  const runs = (a: Message | undefined, b: Message | undefined) =>
    !!a &&
    !!b &&
    a.type !== "system" &&
    b.type !== "system" &&
    a.direction === b.direction &&
    dayOf(a.sentAt, tz) === dayOf(b.sentAt, tz) &&
    (!isGroup || a.senderJid === b.senderJid) &&
    b.sentAt - a.sentAt <= 10 * 60_000;
  const onChat = (c: Chat) => {
    setChat(c);
    onChanged();
    void api<ThreadData>(`/accounts/${account}/chats/${chatId}?limit=1`).then((d) => setEvents(d.events), () => {});
  };
  const infoProps = chat ? { account, chat, events, refs, tz, now, onEvents: setEvents, onRefs: setRefs } : null;

  return (
    <div className="flex min-h-0 flex-1 bg-surface">
      <div className="relative flex min-w-0 flex-1 flex-col">
        <header className="@container/head box-content flex h-[52px] shrink-0 items-center gap-1 border-b border-hairline pt-[env(safe-area-inset-top)] pr-3 pl-1.5 md:gap-2 md:pl-4">
          <IconButton aria-label="Kembali ke daftar chat" className="size-10 md:hidden [&_svg]:size-5" render={<a href={backHref} />} onClick={linkClick}>
            <ArrowLeftIcon />
          </IconButton>
          {chat ? (
            <BaseButton
              onClick={toggleInfo}
              aria-label={`Info ${name}`}
              className="flex min-w-0 flex-1 cursor-default items-center gap-2.5 rounded-lg py-1 pr-2 pl-1 text-left outline-none active:bg-tint focus-visible:outline-2 focus-visible:outline-brand md:-ml-1 md:flex-initial md:active:bg-transparent"
            >
              <ChatAvatar account={account} chat={chat} className="size-9 text-[13px] md:size-7 md:text-[11px]" />
              <span className="flex min-w-0 flex-col">
                <span className="truncate text-[15px] leading-5 font-[590] text-strong md:text-[13px] md:leading-[18px]">{name}</span>
                {(sub || refs.length > 0) && (
                  <span className="truncate text-xs leading-4 text-subtle tabular-nums">
                    {[sub, ...refs.map((r) => `${r.system} ${r.ref}`)].filter(Boolean).join(" · ")}
                  </span>
                )}
              </span>
            </BaseButton>
          ) : (
            <span className="flex flex-1 items-center gap-2.5">
              <span className="skeleton block size-7 rounded-full" />
              <Skeleton className="w-32" />
            </span>
          )}
          {chat && (
            <div className="ml-auto flex shrink-0 items-center gap-2 md:gap-1.5">
              <TriageActions account={account} chat={chat} tz={tz} onChat={onChat} onAdvance={onAdvance} />
              <span aria-hidden="true" className="mx-0.5 h-4 w-px bg-line max-sm:hidden" />
              <IconButton aria-label="Info chat" aria-expanded={infoOpen} onClick={toggleInfo} className="max-sm:hidden aria-expanded:bg-tint aria-expanded:text-text">
                <SidebarSimpleIcon className="-scale-x-100" />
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
          tabIndex={-1}
          className="min-h-0 flex-1 overflow-y-auto overscroll-contain px-3 pb-4 outline-none md:px-6 md:pb-5"
        >
          {!chat ? (
            <ThreadSkeleton />
          ) : (
            <div role="log" aria-label={`Pesan dengan ${name}`} className="mx-auto flex min-h-full max-w-[44rem] flex-col justify-end">
              <div ref={top} className="mb-auto flex min-h-12 items-center justify-center pt-3">
                {older === "loading" && <Spinner label="Memuat pesan lama" />}
                {older === "error" && (
                  <Button size="sm" onClick={() => setOlder("idle")}>
                    Gagal memuat. Coba lagi
                  </Button>
                )}
                {!hasOlder && messages.length > 0 && <p className="text-xs text-subtle">Awal percakapan yang tersimpan</p>}
              </div>
              {messages.length === 0 && <p className="py-10 text-center text-[13px] text-subtle">Belum ada pesan</p>}
              {messages.map((m, i) => {
                const prev = messages[i - 1];
                const next = messages[i + 1];
                const header = !prev || dayOf(prev.sentAt, tz) !== dayOf(m.sentAt, tz);
                return (
                  <Fragment key={m.id}>
                    {header && (
                      <p className="sticky top-2 z-10 mx-auto my-4 flex h-6 w-fit items-center rounded-full bg-surface/85 px-2.5 text-xs font-medium text-subtle shadow-[0_0_0_1px_var(--line)] backdrop-blur-sm">
                        {dayLabel(m.sentAt, now, tz)}
                      </p>
                    )}
                    {m.type === "system" ? (
                      <SystemLine m={m} />
                    ) : (
                      <Bubble
                        m={m}
                        account={account}
                        chatId={chatId}
                        tz={tz}
                        group={isGroup}
                        first={header || !runs(prev, m)}
                        last={!runs(m, next)}
                        theirName={name}
                        target={m.id === around}
                        onMedia={onMedia}
                      />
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
            className="fade-in absolute right-4 bottom-14 z-20 rounded-full shadow-lg max-md:bottom-[calc(4.5rem+env(safe-area-inset-bottom))] max-md:size-10"
            onClick={() => {
              if (hasNewer) navigate(newestHref, { replace: true });
              else scroller.current?.scrollTo({ top: scroller.current.scrollHeight, behavior: "smooth" });
            }}
          >
            <ArrowDownIcon />
          </IconButton>
        )}

        {/* Read only: replying happens in WhatsApp, so the footer says so and hands over in one tap. */}
        <footer className="flex min-h-11 shrink-0 items-center gap-2 border-t border-hairline px-4 pt-1.5 pb-[max(0.375rem,env(safe-area-inset-bottom))] max-md:min-h-14 max-md:pt-2 max-md:pb-[max(0.5rem,env(safe-area-inset-bottom))]">
          <LockSimpleIcon aria-hidden="true" className="size-3.5 shrink-0 text-placeholder" />
          <p className="min-w-0 flex-1 text-xs text-subtle">Hanya baca</p>
          {link && (
            <Button size="md" render={<a href={link} target="_blank" rel="noreferrer noopener" />}>
              <WhatsappLogoIcon aria-hidden="true" />
              Balas di WhatsApp
            </Button>
          )}
        </footer>
      </div>

      {wide && docked && (
        <aside aria-label={infoProps ? infoTitle(infoProps.chat) : "Info chat"} className="flex w-[300px] shrink-0 flex-col border-l border-hairline">
          {infoProps ? (
            <>
              <InfoHeader chat={infoProps.chat} onClose={() => setDocked(false)} />
              <InfoBody {...infoProps} />
            </>
          ) : (
            <div aria-hidden="true" className="flex flex-col gap-3 px-4 pt-[70px]">
              <Skeleton className="w-40" />
              <Skeleton className="w-28" />
            </div>
          )}
        </aside>
      )}
      {infoProps && !wide && <ChatInfo open={drawer} onOpenChange={setDrawer} {...infoProps} />}
    </div>
  );
}
