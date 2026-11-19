import { Collapsible, CollapsiblePanel, CollapsibleTrigger } from "@ui-sdk/react/collapsible";
import { Timeline, TimelineDescription, TimelineItem, TimelineMarker, TimelineTime, TimelineTitle } from "@ui-sdk/react/timeline";
import { toast } from "@ui-sdk/react/toast";
import { ArrowLeftIcon, ArrowSquareOutIcon, BellSlashIcon, CheckCircleIcon, CircleDashedIcon, CircleIcon, PlusIcon, TrashIcon, XIcon } from "@phosphor-icons/react";
import { clsx } from "clsx";
import { useState, type ReactNode } from "react";
import { api, post } from "../lib/api.ts";
import { chatName, isSnoozed, LATE_MS, stamp, waitingFor, waNumber } from "../lib/format.ts";
import type { Chat, ChatEvent, ExternalRef } from "../lib/types.ts";
import { Button, IconButton } from "../ui/button.tsx";
import { Field, Input, Textarea } from "../ui/form.tsx";
import { ChatAvatar } from "../ui/misc.tsx";
import { Panel, Tip } from "../ui/popups.tsx";

const STATE_TEXT: Record<string, string> = { done: "Ditandai selesai", snoozed: "Ditunda", open: "Dibuka lagi" };

function eventTitle(e: ChatEvent, now: number, tz: string): string {
  if (e.kind !== "state") return e.body ?? "";
  try {
    const b = JSON.parse(e.body ?? "{}") as { to?: string; until?: number | null };
    const label = STATE_TEXT[b.to ?? ""] ?? b.to ?? "";
    return b.to === "snoozed" && b.until ? `${label} sampai ${stamp(b.until, now, tz)}` : label || "Status diubah";
  } catch {
    return "Status diubah";
  }
}

const SECTION_TITLE = "text-xs font-medium text-subtle";

function Section({ title, action, children }: { title: string; action?: ReactNode; children: ReactNode }) {
  return (
    <section className="flex flex-col gap-2 border-t border-hairline px-4 py-4">
      <div className="flex h-6 items-center justify-between gap-2">
        <h3 className={SECTION_TITLE}>{title}</h3>
        {action}
      </div>
      {children}
    </section>
  );
}

/** One property, label left and value right, as in Linear's issue sidebar. */
function Prop({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="grid min-h-8 grid-cols-[5.5rem_minmax(0,1fr)] items-center gap-2 text-[13px]">
      <dt className="text-subtle">{label}</dt>
      <dd className="flex min-w-0 items-center gap-1.5 text-text [&_svg]:size-3.5 [&_svg]:shrink-0">{children}</dd>
    </div>
  );
}

function StateValue({ chat, now, tz }: { chat: Chat; now: number; tz: string }) {
  if (chat.state === "done") {
    return (
      <>
        <CheckCircleIcon aria-hidden="true" weight="fill" className="text-ok" />
        Selesai
      </>
    );
  }
  if (isSnoozed(chat, now)) {
    return (
      <>
        <BellSlashIcon aria-hidden="true" className="text-subtle" />
        <span className="truncate">Ditunda sampai {stamp(chat.snoozedUntil!, now, tz)}</span>
      </>
    );
  }
  if (chat.needsReply && chat.unansweredCount > 0) {
    return (
      <>
        <CircleDashedIcon aria-hidden="true" weight="bold" className="text-warn" />
        Belum dibalas
      </>
    );
  }
  return (
    <>
      <CircleIcon aria-hidden="true" weight="bold" className="text-subtle" />
      Terbuka
    </>
  );
}

function Refs({ account, chat, refs, onRefs }: { account: string; chat: Chat; refs: ExternalRef[]; onRefs: (r: ExternalRef[]) => void }) {
  const [open, setOpen] = useState(false);
  const [system, setSystem] = useState("");
  const [ref, setRef] = useState("");
  const [url, setUrl] = useState("");
  const [error, setError] = useState<string | null>(null);
  const base = `/accounts/${account}/chats/${chat.id}/refs`;

  async function add() {
    setError(null);
    try {
      const res = await post<{ refs: ExternalRef[] }>(base, { system: system.trim().toLowerCase(), ref: ref.trim(), url: url.trim() || null });
      onRefs(res.refs);
      setSystem("");
      setRef("");
      setUrl("");
      setOpen(false);
    } catch (e) {
      setError((e as Error).message);
    }
  }

  return (
    <Collapsible open={open} onOpenChange={setOpen} render={<section className="flex flex-col gap-2 border-t border-hairline px-4 py-4" />}>
      <div className="flex h-6 items-center justify-between gap-2">
        <h3 className={SECTION_TITLE}>Referensi</h3>
        <Tip label="Tambah referensi">
          <CollapsibleTrigger
            aria-label="Tambah referensi"
            className="flex size-6 cursor-default items-center justify-center rounded-md text-subtle outline-none hover:bg-tint hover:text-text focus-visible:outline-2 focus-visible:outline-brand data-open:hidden"
          >
            <PlusIcon aria-hidden="true" className="size-3.5" />
          </CollapsibleTrigger>
        </Tip>
      </div>
      {refs.length > 0 && (
        <ul className="-mx-1.5 flex flex-col">
          {refs.map((r) => (
            <li key={r.id} className="group flex min-h-8 items-center gap-2 rounded-md px-1.5 text-[13px] hover:bg-tint">
              <span className="max-w-[45%] shrink-0 truncate font-mono text-xs text-subtle">{r.system}</span>
              {r.url ? (
                <a href={r.url} target="_blank" rel="noreferrer noopener" className="flex min-w-0 items-center gap-1 text-text outline-none hover:text-strong focus-visible:outline-2 focus-visible:outline-brand">
                  <span className="truncate">{r.ref}</span>
                  <ArrowSquareOutIcon aria-hidden="true" className="size-3 shrink-0 text-subtle" />
                </a>
              ) : (
                <span className="truncate text-text">{r.ref}</span>
              )}
              <IconButton
                size="sm"
                aria-label={`Hapus ${r.system} ${r.ref}`}
                data-agent-confirm={`Menghapus referensi ${r.system} ${r.ref} dari chat ini`}
                className="ml-auto size-6! text-subtle opacity-100 md:opacity-0 md:group-hover:opacity-100 md:focus-visible:opacity-100 [&_svg]:size-3.5!"
                onClick={async () => {
                  try {
                    const res = await api<{ refs: ExternalRef[] }>(`${base}/${r.id}`, { method: "DELETE" });
                    onRefs(res.refs);
                    toast(`Menghapus ${r.ref}`);
                  } catch (e) {
                    toast.error((e as Error).message);
                  }
                }}
              >
                <TrashIcon />
              </IconButton>
            </li>
          ))}
        </ul>
      )}
      {refs.length === 0 && !open && <p className="text-[13px] text-subtle">Belum ada</p>}
      <CollapsiblePanel className="disclose">
        <form
          className="flex flex-col gap-3 pt-1"
          onSubmit={(e) => {
            e.preventDefault();
            void add();
          }}
        >
          <div className="grid grid-cols-[6rem_minmax(0,1fr)] gap-2">
            <Field label="Sistem">
              <Input required value={system} onValueChange={setSystem} placeholder="vorneo" pattern="[a-z0-9][a-z0-9_\-]{0,39}" autoCapitalize="off" className="h-8 text-[13px]" />
            </Field>
            <Field label="Ref">
              <Input required value={ref} onValueChange={setRef} placeholder="D-1024" maxLength={200} className="h-8 text-[13px]" />
            </Field>
          </div>
          <Field label="Tautan (opsional)" error={error}>
            <Input type="url" value={url} onValueChange={setUrl} placeholder="https://…" className="h-8 text-[13px]" />
          </Field>
          <div className="flex justify-end gap-2">
            <Button variant="ghost" size="sm" onClick={() => setOpen(false)}>
              Batal
            </Button>
            <Button type="submit" size="sm">
              Simpan referensi
            </Button>
          </div>
        </form>
      </CollapsiblePanel>
    </Collapsible>
  );
}

function Notes({ account, chat, events, tz, onEvents }: { account: string; chat: Chat; events: ChatEvent[]; tz: string; onEvents: (e: ChatEvent[]) => void }) {
  const [text, setText] = useState("");
  const now = Date.now();
  async function save() {
    const body = text.trim();
    if (!body) return;
    try {
      const res = await post<{ events: ChatEvent[] }>(`/accounts/${account}/chats/${chat.id}/notes`, { body });
      onEvents(res.events);
      setText("");
    } catch (e) {
      toast.error((e as Error).message);
    }
  }
  return (
    <Section title="Catatan">
      {events.length > 0 && (
        <Timeline aria-label="Riwayat catatan" className="flex flex-col gap-3">
          {events.map((e) =>
            e.kind === "note" ? (
              <TimelineItem key={e.id} className="flex flex-col gap-1.5 rounded-lg bg-elevated px-3 py-2.5 ring-edge">
                <TimelineDescription className="flex min-w-0 items-baseline gap-1.5 text-xs text-subtle">
                  <span className="min-w-0 truncate font-medium text-label">{e.actor}</span>
                  <TimelineTime dateTime={new Date(e.createdAt).toISOString()} className="shrink-0 tabular-nums">
                    {stamp(e.createdAt, now, tz)}
                  </TimelineTime>
                </TimelineDescription>
                <TimelineTitle className="text-[13px] leading-5 break-words whitespace-pre-wrap text-text [overflow-wrap:anywhere]">{eventTitle(e, now, tz)}</TimelineTitle>
              </TimelineItem>
            ) : (
              <TimelineItem key={e.id} className="flex min-w-0 items-baseline gap-2 px-1 text-xs text-subtle">
                <TimelineMarker className="size-1.5 shrink-0 translate-y-[-1px] self-center rounded-full bg-inactive" />
                <TimelineTitle className="min-w-0 text-label">
                  {eventTitle(e, now, tz)}
                  <TimelineDescription className="inline text-subtle">
                    {" "}
                    · <span className="break-all">{e.actor}</span> ·{" "}
                    <TimelineTime dateTime={new Date(e.createdAt).toISOString()} className="tabular-nums">
                      {stamp(e.createdAt, now, tz)}
                    </TimelineTime>
                  </TimelineDescription>
                </TimelineTitle>
              </TimelineItem>
            ),
          )}
        </Timeline>
      )}
      <form
        className="flex flex-col gap-2"
        onSubmit={(e) => {
          e.preventDefault();
          void save();
        }}
      >
        <Field label="Catatan baru" hideLabel>
          <Textarea
            value={text}
            onValueChange={setText}
            maxLength={4000}
            submitShortcut="mod+enter"
            onSubmit={() => void save()}
            placeholder="Tulis catatan…"
            className="min-h-16 text-[13px]"
          />
        </Field>
        <Button type="submit" size="sm" className="self-end" disabled={!text.trim()}>
          Simpan catatan
        </Button>
      </form>
    </Section>
  );
}

type InfoProps = {
  account: string;
  chat: Chat;
  events: ChatEvent[];
  refs: ExternalRef[];
  tz: string;
  now: number;
  onEvents: (e: ChatEvent[]) => void;
  onRefs: (r: ExternalRef[]) => void;
};

export const infoTitle = (chat: Chat) => (chat.kind === "group" ? "Info grup" : "Info kontak");

/** The chat's properties, refs and notes: docked beside the thread on wide screens, a drawer otherwise. */
export function InfoBody({ account, chat, events, refs, tz, now, onEvents, onRefs }: InfoProps) {
  const name = chatName(chat);
  const number = chat.kind === "dm" ? waNumber(chat.waId) : null;
  const waiting = chat.needsReply && chat.awaitingSince && chat.state === "open" && !isSnoozed(chat, now);
  const late = waiting && now - chat.awaitingSince! > LATE_MS;
  return (
    <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain pb-[env(safe-area-inset-bottom)]">
      <div className="flex items-center gap-3 px-4 pt-4 pb-3">
        <ChatAvatar account={account} chat={chat} size={40} />
        <div className="flex min-w-0 flex-col">
          <p className="line-clamp-2 text-sm font-[590] break-words text-strong">{name}</p>
          {chat.profileName && chat.profileName !== name && <p className="truncate text-xs text-subtle">~{chat.profileName}</p>}
        </div>
      </div>
      <dl className="flex flex-col px-4 pb-3">
        <Prop label="Status">
          <StateValue chat={chat} now={now} tz={tz} />
        </Prop>
        {waiting && (
          <Prop label="Menunggu">
            <span className={clsx("tabular-nums", late && "font-medium text-warn-text")}>{waitingFor(chat.awaitingSince!, now)}</span>
          </Prop>
        )}
        {number && number !== name && (
          <Prop label="Nomor">
            <span className="truncate tabular-nums">{number}</span>
          </Prop>
        )}
        {chat.kind === "group" && <Prop label="Jenis">Grup</Prop>}
      </dl>
      <Refs account={account} chat={chat} refs={refs} onRefs={onRefs} />
      <Notes account={account} chat={chat} events={events} tz={tz} onEvents={onEvents} />
    </div>
  );
}

export function InfoHeader({ chat, onClose }: { chat: Chat; onClose: () => void }) {
  return (
    <header className="box-content flex h-[52px] shrink-0 items-center gap-2 border-b border-hairline pt-[env(safe-area-inset-top)] pr-2 pl-4 max-sm:gap-1 max-sm:pl-1.5">
      <h2 className="flex-1 text-[13px] font-[590] text-strong max-sm:text-[17px]">{infoTitle(chat)}</h2>
      {/* On a phone the panel is a whole page, so it closes with a back arrow on the left. */}
      <IconButton aria-label="Tutup info" onClick={onClose} className="max-sm:order-first max-sm:size-10 max-sm:[&_svg]:size-5">
        <ArrowLeftIcon className="sm:hidden" />
        <XIcon className="max-sm:hidden" />
      </IconButton>
    </header>
  );
}

export function ChatInfo({ open, onOpenChange, ...props }: InfoProps & { open: boolean; onOpenChange: (o: boolean) => void }) {
  return (
    <Panel open={open} onOpenChange={onOpenChange} title={infoTitle(props.chat)} className="sm:w-[min(22rem,100vw)]!">
      <InfoHeader chat={props.chat} onClose={() => onOpenChange(false)} />
      <InfoBody {...props} />
    </Panel>
  );
}
