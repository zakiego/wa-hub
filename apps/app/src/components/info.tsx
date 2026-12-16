import { Collapsible, CollapsiblePanel, CollapsibleTrigger } from "@ui-sdk/react/collapsible";
import { Timeline, TimelineDescription, TimelineItem, TimelineTime, TimelineTitle } from "@ui-sdk/react/timeline";
import { toast } from "@ui-sdk/react/toast";
import { ArrowSquareOutIcon, PlusIcon, TrashIcon } from "@phosphor-icons/react";
import { useState, type ReactNode } from "react";
import { api, post } from "../lib/api.ts";
import { chatName, stamp, waNumber } from "../lib/format.ts";
import type { Chat, ChatEvent, ExternalRef } from "../lib/types.ts";
import { Button, IconButton } from "../ui/button.tsx";
import { Field, Input, Textarea } from "../ui/form.tsx";
import { ChatAvatar } from "../ui/misc.tsx";
import { Tip } from "../ui/popups.tsx";

const SECTION_TITLE = "text-xs font-medium text-subtle";
// Each group sits under a 12px label, a hairline apart from the next.
const SECTION = "flex flex-col gap-2.5 border-t border-hairline px-4 py-4";

function Section({ title, action, children }: { title: string; action?: ReactNode; children: ReactNode }) {
  return (
    <section className={SECTION}>
      <div className="flex h-7 items-center justify-between gap-2">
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
    <div className="grid min-h-8 grid-cols-[6rem_minmax(0,1fr)] items-center gap-2 text-sm">
      <dt className="text-subtle">{label}</dt>
      <dd className="flex min-w-0 items-center gap-1.5 text-text [&_svg]:size-3.5 [&_svg]:shrink-0">{children}</dd>
    </div>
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
    <Collapsible open={open} onOpenChange={setOpen} render={<section className={SECTION} />}>
      <div className="flex h-7 items-center justify-between gap-2">
        <h3 className={SECTION_TITLE}>Referensi</h3>
        <Tip label="Tambah referensi">
          <CollapsibleTrigger
            aria-label="Tambah referensi"
            className="flex size-7 cursor-default items-center justify-center rounded-lg text-subtle outline-none hover:bg-tint hover:text-text focus-visible:outline-2 focus-visible:outline-brand data-open:hidden"
          >
            <PlusIcon aria-hidden="true" className="size-3.5" />
          </CollapsibleTrigger>
        </Tip>
      </div>
      {refs.length > 0 && (
        <ul className="-mx-2 flex flex-col gap-1">
          {refs.map((r) => (
            <li key={r.id} className="group flex min-h-8 items-center gap-2 rounded-lg px-2 text-sm hover:bg-tint">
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
                className="ml-auto size-6! rounded-md! text-subtle opacity-100 md:opacity-0 md:group-hover:opacity-100 md:focus-visible:opacity-100 [&_svg]:size-3.5!"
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
      {refs.length === 0 && !open && <p className="text-sm text-subtle">Belum ada</p>}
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
              <Input required value={system} onValueChange={setSystem} placeholder="vorneo" pattern="[a-z0-9][a-z0-9_\-]{0,39}" autoCapitalize="off" className="h-9 text-sm" />
            </Field>
            <Field label="Ref">
              <Input required value={ref} onValueChange={setRef} placeholder="D-1024" maxLength={200} className="h-9 text-sm" />
            </Field>
          </div>
          <Field label="Tautan (opsional)" error={error}>
            <Input type="url" value={url} onValueChange={setUrl} placeholder="https://…" className="h-9 text-sm" />
          </Field>
          <div className="flex justify-end gap-2">
            <Button variant="ghost" onClick={() => setOpen(false)}>
              Batal
            </Button>
            <Button type="submit">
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
      {events.some((e) => e.kind === "note") && (
        <Timeline aria-label="Riwayat catatan" className="flex flex-col gap-2">
          {events.map((e) =>
            e.kind === "note" ? (
              <TimelineItem key={e.id} className="flex flex-col gap-1.5 rounded-xl bg-elevated px-3 py-2.5 ring-edge">
                <TimelineDescription className="flex min-w-0 items-baseline gap-1.5 text-xs text-subtle">
                  <span className="min-w-0 truncate font-medium text-label">{e.actor}</span>
                  <TimelineTime dateTime={new Date(e.createdAt).toISOString()} className="shrink-0 tabular-nums">
                    {stamp(e.createdAt, now, tz)}
                  </TimelineTime>
                </TimelineDescription>
                <TimelineTitle className="text-sm leading-5 break-words whitespace-pre-wrap text-text [overflow-wrap:anywhere]">{e.body}</TimelineTitle>
              </TimelineItem>
            ) : null,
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
            className="min-h-20 text-sm"
          />
        </Field>
        <Button type="submit" className="self-end" disabled={!text.trim()}>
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
export function InfoBody({ account, chat, events, refs, tz, onEvents, onRefs }: InfoProps) {
  const name = chatName(chat);
  const number = chat.kind === "dm" ? waNumber(chat.waId) : null;
  return (
    <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain pb-[env(safe-area-inset-bottom)]">
      <div className="flex items-center gap-3 px-4 pt-5 pb-4">
        <ChatAvatar account={account} chat={chat} size={40} />
        <div className="flex min-w-0 flex-col gap-0.5">
          <p className="line-clamp-2 text-base leading-5 font-semibold break-words text-strong [overflow-wrap:anywhere]">{name}</p>
          {chat.profileName && chat.profileName !== name && <p className="truncate text-xs text-subtle">~{chat.profileName}</p>}
        </div>
      </div>
      <dl className="flex flex-col px-4 pb-4">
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
