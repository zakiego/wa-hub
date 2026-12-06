import { Button as BaseButton } from "@ui-sdk/react/button";
import { toast } from "@ui-sdk/react/toast";
import { ArrowDownIcon, ArrowLeftIcon, InfoIcon, LightbulbIcon, SidebarSimpleIcon, WarningCircleIcon, XIcon } from "@phosphor-icons/react";
import { Fragment, lazy, Suspense, useCallback, useEffect, useLayoutEffect, useRef, useState } from "react";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { api, post, useResource } from "../lib/api.ts";
import { THREAD_PAGE, threadPath } from "../lib/paths.ts";
import { chatName, dayLabel, dayOf, waMe, waNumber } from "../lib/format.ts";
import { useMediaQuery, useStoredFlag } from "../lib/hooks.ts";
import { linkClick, navigate } from "../lib/router.ts";
import type { Chat, ChatEvent, ExternalRef, Media, Message, Outbox, OutboxItem, Thread as ThreadData } from "../lib/types.ts";
import { Button, IconButton } from "../ui/button.tsx";
import { ChatAvatar, Empty, Skeleton, ThreadSkeleton } from "../ui/misc.tsx";
import { Panel } from "../ui/popups.tsx";
import { Composer, ReadOnlyFooter, type ComposerHandle } from "./composer.tsx";
import { InfoBody, infoTitle } from "./info.tsx";
import { Spinner } from "./media.tsx";
import { Bubble, PendingBubble, SystemLine } from "./message.tsx";
import { TriageActions } from "./triage.tsx";

const PAGE = THREAD_PAGE;

// The advisor brings the AI SDK and a markdown renderer: loaded when its panel first opens.
const AdvisorBody = lazy(() => import("./advisor.tsx").then((m) => ({ default: m.AdvisorBody })));

type Side = "advisor" | "info";

function readSide(advisor: boolean): Side {
  try {
    const v = localStorage.getItem("wa-hub:side");
    if (v === "info" || (v === "advisor" && advisor)) return v;
  } catch {
    // Private mode: the default below.
  }
  return advisor ? "advisor" : "info";
}


/** The panel beside a chat: reply drafts and the chat's info, one tab each. Docked on wide screens, a drawer otherwise. */
function SidePanel({
  side,
  onSide,
  onClose,
  advisor,
  info,
  chat,
}: {
  side: Side;
  onSide: (s: Side) => void;
  onClose: () => void;
  advisor: React.ReactNode | null;
  info: React.ReactNode;
  chat: Chat | null;
}) {
  return (
    <Tabs value={advisor ? side : "info"} onValueChange={(v) => v && onSide(v as Side)} className="min-h-0 flex-1 gap-0">
      <header className="box-content flex h-[52px] shrink-0 items-center gap-2 border-b border-hairline pt-[env(safe-area-inset-top)] pr-2 pl-4 max-sm:gap-1 max-sm:pl-1.5">
        {advisor ? (
          <TabsList variant="line" aria-label="Panel chat" className="flex-1 justify-start gap-3 max-sm:order-last max-sm:pl-1">
            <TabsTrigger value="advisor" className="flex-none">
              <LightbulbIcon />
              Saran
            </TabsTrigger>
            <TabsTrigger value="info" className="flex-none">
              <InfoIcon />
              Info
            </TabsTrigger>
          </TabsList>
        ) : (
          <h2 className="flex-1 text-sm font-[590] text-strong max-sm:text-xl">{chat ? infoTitle(chat) : "Info chat"}</h2>
        )}
        {/* On a phone the panel is a whole page, so it closes with a back arrow on the left. */}
        <IconButton aria-label="Tutup panel" onClick={onClose} className="max-sm:order-first max-sm:size-10 max-sm:[&_svg]:size-5">
          <ArrowLeftIcon className="sm:hidden" />
          <XIcon className="max-sm:hidden" />
        </IconButton>
      </header>
      {advisor && (
        <TabsContent value="advisor" className="flex min-h-0 flex-col">
          {advisor}
        </TabsContent>
      )}
      <TabsContent value="info" className="flex min-h-0 flex-col">
        {info}
      </TabsContent>
    </Tabs>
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
  onAdvance,
  canSend = false,
  advisor = false,
}: {
  account: string;
  tz: string;
  /** The account may send texts (its policy and this identity's scope). */
  canSend?: boolean;
  /** The reply advisor is on for the account. */
  advisor?: boolean;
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
  const [side, setSideState] = useState<Side>(() => readSide(advisor));
  const setSide = (s: Side) => {
    setSideState(s);
    try {
      localStorage.setItem("wa-hub:side", s);
    } catch {
      // Private mode: the choice lasts for this page only.
    }
  };
  const panelOpen = wide ? docked : drawer;
  const setPanel = (open: boolean) => (wide ? setDocked(open) : setDrawer(open));
  const togglePanel = () => setPanel(!panelOpen);
  /** Opens the panel on a tab; pressed again on that tab, it closes. */
  const show = (s: Side) => {
    if (panelOpen && side === s) return setPanel(false);
    setSide(s);
    setPanel(true);
  };
  const composer = useRef<ComposerHandle>(null);
  const useDraft = (text: string) => {
    if (!canSend) {
      void navigator.clipboard.writeText(text).then(
        () => toast("Draf tersalin. Tempel di WhatsApp"),
        () => toast.error("Tidak bisa menyalin"),
      );
      return;
    }
    composer.current?.fill(text);
    // Below the docked width the panel covers the chat: step aside so the draft can be read and sent.
    if (!wide) setDrawer(false);
  };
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
  const refreshTail = useCallback(async () => {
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
  }, [account, chatId]);
  useEffect(() => {
    if (hasNewer || !hasChat) return;
    const t = setInterval(() => {
      if (document.visibilityState === "visible") void refreshTail();
    }, 30_000);
    return () => clearInterval(t);
  }, [hasChat, hasNewer, refreshTail]);

  // Texts on their way out. While one is in flight the outbox is asked every second or so; once it's sent, the thread's
  // tail is read again so the real message takes the pending bubble's place.
  const [outbox, setOutbox] = useState<OutboxItem[]>([]);
  const [dropped, setDropped] = useState<number[]>([]);
  const inFlight = outbox.some((o) => o.status === "queued" || o.status === "sending");
  const loadOutbox = useCallback(async () => {
    try {
      const out = await api<Outbox>(`/accounts/${account}/chats/${chatId}/outbox`);
      setOutbox((have) => {
        if (out.messages.some((o) => o.status === "sent" && have.find((h) => h.id === o.id)?.status !== "sent")) void refreshTail();
        // A poll that left before a send was queued doesn't know it yet: keep it.
        const known = new Set(out.messages.map((o) => o.id));
        const newer = have.filter((h) => !known.has(h.id) && h.createdAt >= out.now - 5_000 && (h.status === "queued" || h.status === "sending"));
        return [...out.messages, ...newer];
      });
    } catch {
      // Asked again on the next tick.
    }
  }, [account, chatId, refreshTail]);
  useEffect(() => {
    if (!canSend) return;
    void loadOutbox();
  }, [canSend, loadOutbox]);
  useEffect(() => {
    if (!inFlight) return;
    const t = setInterval(() => void loadOutbox(), 1_200);
    return () => clearInterval(t);
  }, [inFlight, loadOutbox]);

  const send = useCallback(
    async (text: string) => {
      setAtBottom(true);
      try {
        const out = await post<{ message: OutboxItem }>(`/accounts/${account}/chats/${chatId}/messages`, { body: text });
        onChanged();
        // On a search hit's page the newest messages aren't loaded: open them, and the
        // pending bubble comes with the outbox the new page reads.
        if (hasNewer) return navigate(newestHref, { replace: true });
        setOutbox((have) => [...have.filter((o) => o.id !== out.message.id), out.message]);
      } catch (e) {
        composer.current?.fill(text);
        toast.error((e as Error).message);
      }
    },
    [account, chatId, hasNewer, newestHref, onChanged],
  );

  useLayoutEffect(() => {
    const box = scroller.current;
    if (box && atBottom && landed.current && !hasNewer) box.scrollTop = box.scrollHeight;
    // Only a new tail should pull the view down, not older pages above.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [messages.at(-1)?.id, outbox.length]);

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
  // A sent text shows as pending until its real message is in the thread.
  const arrived = new Set(messages.map((m) => m.waMessageId));
  const pending = outbox.filter((o) => !dropped.includes(o.id) && !(o.status === "sent" && o.waMessageId && arrived.has(o.waMessageId)));
  const info = infoProps ? (
    <InfoBody {...infoProps} />
  ) : (
    <div aria-hidden="true" className="flex flex-col gap-3 px-4 pt-5">
      <Skeleton className="w-40" />
      <Skeleton className="w-28" />
    </div>
  );
  const panel = (
    <SidePanel
      side={side}
      onSide={setSide}
      onClose={() => setPanel(false)}
      chat={chat}
      info={info}
      advisor={
        advisor && chat ? (
          <Suspense fallback={<Spinner label="Memuat saran" />}>
            <AdvisorBody key={chatId} account={account} chatId={chatId} onUse={useDraft} />
          </Suspense>
        ) : null
      }
    />
  );

  return (
    <div className="flex min-h-0 flex-1 bg-surface">
      <div className="relative flex min-w-0 flex-1 flex-col">
        <header className="@container/head box-content flex h-[52px] shrink-0 items-center gap-1 border-b border-hairline pt-[env(safe-area-inset-top)] pr-3 pl-1.5 md:gap-2 md:pl-4">
          <IconButton aria-label="Kembali ke daftar chat" className="size-10 md:hidden [&_svg]:size-5" render={<a href={backHref} />} onClick={linkClick}>
            <ArrowLeftIcon />
          </IconButton>
          {chat ? (
            <BaseButton
              onClick={() => show("info")}
              aria-label={`Info ${name}`}
              className="flex min-w-0 flex-1 cursor-default items-center gap-2.5 rounded-lg py-1 pr-2 pl-1 text-left outline-none active:bg-tint focus-visible:outline-2 focus-visible:outline-brand md:-ml-1 md:flex-initial md:active:bg-transparent"
            >
              <ChatAvatar account={account} chat={chat} className="size-9 text-sm md:size-7 md:text-2xs" />
              <span className="flex min-w-0 flex-col">
                <span className="truncate text-lg leading-5 font-[590] text-strong md:text-sm md:leading-[18px]">{name}</span>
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
              <IconButton aria-label={advisor ? "Panel samping" : "Info chat"} aria-expanded={panelOpen} onClick={togglePanel} className="max-sm:hidden aria-expanded:bg-tint aria-expanded:text-text">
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
          className="wallpaper min-h-0 flex-1 overflow-y-auto overscroll-contain px-2 pb-3 outline-none md:px-5 md:pb-4"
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
                {!hasOlder && messages.length > 0 && <p className="bubble-shadow rounded-lg bg-bubble-in px-2.5 py-1 text-xs text-subtle">Awal percakapan yang tersimpan</p>}
              </div>
              {messages.length === 0 && pending.length === 0 && <p className="py-10 text-center text-sm text-subtle">Belum ada pesan</p>}
              {messages.map((m, i) => {
                const prev = messages[i - 1];
                const next = messages[i + 1];
                const header = !prev || dayOf(prev.sentAt, tz) !== dayOf(m.sentAt, tz);
                return (
                  <Fragment key={m.id}>
                    {header && (
                      <p className="bubble-shadow sticky top-2 z-10 mx-auto my-3 flex h-6 w-fit items-center rounded-lg bg-bubble-in px-2.5 text-xs font-medium text-subtle">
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
              {!hasNewer &&
                pending.map((o, i) => (
                  <PendingBubble
                    key={o.id}
                    item={o}
                    tz={tz}
                    first={i === 0 ? messages.at(-1)?.direction !== "out" : false}
                    onRetry={() => {
                      setDropped((d) => [...d, o.id]);
                      void send(o.body);
                    }}
                    onDismiss={() => setDropped((d) => [...d, o.id])}
                  />
                ))}
            </div>
          )}
        </div>

        {chat && (!atBottom || hasNewer) && (
          <IconButton
            variant="secondary"
            aria-label="Ke pesan terbaru"
            className="fade-in absolute right-4 bottom-[4.5rem] z-20 rounded-full shadow-lg max-md:bottom-[calc(4.75rem+env(safe-area-inset-bottom))] max-md:size-10"
            onClick={() => {
              if (hasNewer) navigate(newestHref, { replace: true });
              else scroller.current?.scrollTo({ top: scroller.current.scrollHeight, behavior: "smooth" });
            }}
          >
            <ArrowDownIcon />
          </IconButton>
        )}

        {chat &&
          (canSend ? (
            <Composer ref={composer} key={chatId} account={account} chatId={chatId} onSend={(text) => void send(text)} onAdvise={advisor ? () => show("advisor") : undefined} advising={advisor && panelOpen && side === "advisor"} />
          ) : (
            <ReadOnlyFooter link={link} />
          ))}
      </div>

      {wide && docked && (
        <aside aria-label={advisor || !chat ? "Panel chat" : infoTitle(chat)} className="flex w-[340px] shrink-0 flex-col border-l border-hairline">
          {panel}
        </aside>
      )}
      {!wide && (
        <Panel open={drawer} onOpenChange={setDrawer} title={advisor || !chat ? "Panel chat" : infoTitle(chat)} className="sm:w-[min(23rem,100vw)]!">
          {panel}
        </Panel>
      )}
    </div>
  );
}
