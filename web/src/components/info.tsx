import { Collapsible, CollapsiblePanel, CollapsibleTrigger } from "@ui-sdk/react/collapsible";
import { Timeline, TimelineConnector, TimelineDescription, TimelineItem, TimelineMarker, TimelineTime, TimelineTitle } from "@ui-sdk/react/timeline";
import { toast } from "@ui-sdk/react/toast";
import { ArrowSquareOutIcon, PlusIcon, TrashIcon, WhatsappLogoIcon, XIcon } from "@phosphor-icons/react";
import { useState, type ReactNode } from "react";
import { api, post } from "../lib/api.ts";
import { chatName, stamp, waitingFor, waMe, waNumber } from "../lib/format.ts";
import type { Chat, ChatEvent, ExternalRef } from "../lib/types.ts";
import { Button, IconButton } from "../ui/button.tsx";
import { Field, Input, Textarea } from "../ui/form.tsx";
import { ChatAvatar } from "../ui/misc.tsx";
import { Panel } from "../ui/popups.tsx";
import { isSnoozed } from "./triage.tsx";

const STATE_TEXT: Record<string, string> = { done: "Selesai", snoozed: "Ditunda", open: "Dibuka lagi" };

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

function Section({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section className="flex flex-col gap-3 border-t border-hairline px-5 py-5">
      <h3 className="text-[13px] font-medium text-label">{title}</h3>
      {children}
    </section>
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
    <Section title="Referensi">
      {refs.length > 0 && (
        <ul className="flex flex-col">
          {refs.map((r) => (
            <li key={r.id} className="group flex min-h-9 items-center gap-2 text-sm">
              <span className="shrink-0 font-mono text-xs text-subtle">{r.system}</span>
              {r.url ? (
                <a href={r.url} target="_blank" rel="noreferrer noopener" className="flex min-w-0 items-center gap-1 text-text underline decoration-current/35 underline-offset-2 hover:decoration-current">
                  <span className="truncate">{r.ref}</span>
                  <ArrowSquareOutIcon aria-hidden="true" className="size-3.5 shrink-0 text-subtle" />
                </a>
              ) : (
                <span className="truncate">{r.ref}</span>
              )}
              <IconButton
                size="sm"
                aria-label={`Hapus ${r.system} ${r.ref}`}
                data-agent-confirm={`Menghapus referensi ${r.system} ${r.ref} dari chat ini`}
                className="ml-auto text-subtle opacity-100 md:opacity-0 md:group-hover:opacity-100 md:focus-visible:opacity-100"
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
      <Collapsible open={open} onOpenChange={setOpen}>
        <CollapsibleTrigger className="flex h-[26px] cursor-default items-center gap-1 rounded-md text-xs font-medium text-label outline-none hover:text-text focus-visible:outline-2 focus-visible:outline-brand data-open:hidden">
          <PlusIcon aria-hidden="true" className="size-3.5" />
          Tambah referensi
        </CollapsibleTrigger>
        <CollapsiblePanel className="disclose">
          <form
            className="flex flex-col gap-4"
            onSubmit={(e) => {
              e.preventDefault();
              void add();
            }}
          >
            <div className="grid grid-cols-[7rem_minmax(0,1fr)] gap-3">
              <Field label="Sistem">
                <Input required value={system} onValueChange={setSystem} placeholder="vorneo" pattern="[a-z0-9][a-z0-9_\-]{0,39}" autoCapitalize="off" />
              </Field>
              <Field label="Ref">
                <Input required value={ref} onValueChange={setRef} placeholder="D-1024" maxLength={200} />
              </Field>
            </div>
            <Field label="Tautan (opsional)" error={error}>
              <Input type="url" value={url} onValueChange={setUrl} placeholder="https://…" />
            </Field>
            <div className="flex justify-end gap-2">
              <Button variant="ghost" onClick={() => setOpen(false)}>
                Batal
              </Button>
              <Button type="submit">Simpan referensi</Button>
            </div>
          </form>
        </CollapsiblePanel>
      </Collapsible>
    </Section>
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
        <Timeline aria-label="Riwayat catatan" className="flex flex-col">
          {events.map((e, i) => (
            <TimelineItem key={e.id} className="relative grid grid-cols-[12px_minmax(0,1fr)] gap-x-3 pb-4 last:pb-1">
              <TimelineMarker className={`mt-1.5 size-[7px] justify-self-center rounded-full ${e.kind === "note" ? "bg-label" : "bg-inactive"}`} />
              {i < events.length - 1 && <TimelineConnector className="absolute top-4 bottom-0 left-[5.5px] w-px bg-hairline" />}
              <TimelineTitle className={e.kind === "note" ? "col-start-2 text-sm break-words whitespace-pre-wrap text-text" : "col-start-2 text-sm text-label"}>
                {eventTitle(e, now, tz)}
              </TimelineTitle>
              <TimelineDescription className="col-start-2 flex min-w-0 gap-1 text-xs text-subtle">
                <span className="truncate">{e.actor}</span>
                <span aria-hidden="true">·</span>
                <TimelineTime dateTime={new Date(e.createdAt).toISOString()} className="shrink-0 tabular-nums">
                  {stamp(e.createdAt, now, tz)}
                </TimelineTime>
              </TimelineDescription>
            </TimelineItem>
          ))}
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
          <Textarea value={text} onValueChange={setText} maxLength={4000} submitShortcut="mod+enter" onSubmit={() => void save()} placeholder="Mis. survei Sabtu jam 9" />
        </Field>
        <Button type="submit" className="self-end" disabled={!text.trim()}>
          Simpan catatan
        </Button>
      </form>
    </Section>
  );
}

export function ChatInfo({
  open,
  onOpenChange,
  account,
  chat,
  events,
  refs,
  tz,
  now,
  onEvents,
  onRefs,
}: {
  open: boolean;
  onOpenChange: (o: boolean) => void;
  account: string;
  chat: Chat;
  events: ChatEvent[];
  refs: ExternalRef[];
  tz: string;
  now: number;
  onEvents: (e: ChatEvent[]) => void;
  onRefs: (r: ExternalRef[]) => void;
}) {
  const name = chatName(chat);
  const number = chat.kind === "dm" ? waNumber(chat.waId) : null;
  const link = chat.kind === "dm" ? waMe(chat.waId) : null;
  const title = chat.kind === "group" ? "Info grup" : "Info kontak";
  return (
    <Panel open={open} onOpenChange={onOpenChange} title={title}>
      <header className="flex h-[52px] shrink-0 items-center gap-2 border-b border-line px-2 pt-[env(safe-area-inset-top)]">
        <IconButton aria-label="Tutup info" onClick={() => onOpenChange(false)}>
          <XIcon />
        </IconButton>
        <h2 className="text-sm font-semibold text-strong">{title}</h2>
      </header>
      <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain pb-[env(safe-area-inset-bottom)]">
        <div className="flex flex-col items-center gap-1 px-5 pt-6 pb-5 text-center">
          <span className="pb-2">
            <ChatAvatar account={account} chat={chat} size={64} />
          </span>
          <p className="max-w-full text-base font-semibold break-words text-strong">{name}</p>
          {number && number !== name && <p className="text-sm text-label tabular-nums">{number}</p>}
          {chat.profileName && chat.profileName !== name && <p className="text-sm text-subtle">~{chat.profileName}</p>}
          {link && (
            <Button render={<a href={link} target="_blank" rel="noreferrer noopener" />} className="mt-3">
              <WhatsappLogoIcon aria-hidden="true" />
              Buka di WhatsApp
            </Button>
          )}
        </div>
        {(chat.needsReply || chat.state !== "open") && (
          <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-4 gap-y-2 border-t border-hairline px-5 py-4 text-sm">
            {chat.needsReply && chat.awaitingSince && (
              <>
                <dt className="text-label">Menunggu</dt>
                <dd className="tabular-nums">{waitingFor(chat.awaitingSince, now)}</dd>
              </>
            )}
            {isSnoozed(chat, now) && (
              <>
                <dt className="text-label">Ditunda</dt>
                <dd>sampai {stamp(chat.snoozedUntil!, now, tz)}</dd>
              </>
            )}
            {chat.state === "done" && (
              <>
                <dt className="text-label">Status</dt>
                <dd>Selesai</dd>
              </>
            )}
          </dl>
        )}
        <Refs account={account} chat={chat} refs={refs} onRefs={onRefs} />
        <Notes account={account} chat={chat} events={events} tz={tz} onEvents={onEvents} />
      </div>
    </Panel>
  );
}
