import { Collapsible, CollapsiblePanel, CollapsibleTrigger } from "@ui-sdk/react/collapsible";
import { ArrowUUpLeftIcon, CaretDownIcon, ClockIcon, InfoIcon, MapPinIcon, WarningCircleIcon } from "@phosphor-icons/react";
import { clsx } from "clsx";
import { Fragment, memo } from "react";
import { time, typeLabel } from "../lib/format.ts";
import type { Media, Message, OutboxItem } from "../lib/types.ts";
import { Tip } from "../ui/popups.tsx";
import { MediaBlock } from "./media.tsx";

const URL_RE = /(https?:\/\/[^\s<]+[^\s<.,:;"')\]!?])/g;

function Linkified({ text }: { text: string }) {
  const parts = text.split(URL_RE);
  return (
    <>
      {parts.map((p, i) =>
        i % 2 === 1 ? (
          <a key={i} href={p} target="_blank" rel="noreferrer noopener" className="text-link underline decoration-current/35 underline-offset-2 hover:decoration-current">
            {p}
          </a>
        ) : (
          <Fragment key={i}>{p}</Fragment>
        ),
      )}
    </>
  );
}

export function SystemLine({ m }: { m: Message }) {
  return (
    <p id={`m${m.id}`} className="mx-auto my-3 flex w-fit max-w-[85%] scroll-mt-20 items-start gap-1.5 text-xs leading-5 text-subtle">
      <InfoIcon aria-hidden="true" className="mt-[3px] size-3.5 shrink-0" />
      <span className="text-pretty">{m.body?.trim() || "Info"}</span>
    </p>
  );
}

type BubbleProps = {
  m: Message;
  account: string;
  chatId: number;
  tz: string;
  group: boolean;
  first: boolean;
  last: boolean;
  theirName: string;
  target: boolean;
  onMedia: (messageId: number, media: Media) => void;
};

export const Bubble = memo(function Bubble({ m, account, chatId, tz, group, first, theirName, target, onMedia }: BubbleProps) {
  const out = m.direction === "out";
  const stored = m.media?.status === "stored" && !!m.media.objectKey;
  // A photo, video, sticker or file fills the bubble; a notice ("queued", "expired") reads as text.
  const mediaOnly = !!m.media && stored && !m.body && m.type !== "location";
  const overImage = mediaOnly && (m.media?.kind === "image" || m.media?.kind === "video");
  const sender = group && !out ? m.senderName : null;
  // An edit with its first version keeps the time on the "Versi awal" row, so the body needs no room saved for it.
  const history = !!m.editedAt && m.originalBody != null;
  const meta = (
    <span
      className={clsx(
        "flex items-center gap-1 text-2xs leading-none whitespace-nowrap tabular-nums",
        history ? "text-bubble-meta" : "absolute right-2.5",
        !history && (overImage ? "right-2! bottom-2 rounded-full bg-black/50 px-1.5 py-1 text-white" : "bottom-2 text-bubble-meta"),
      )}
    >
      {m.revokedAt && (
        <span className="flex items-center gap-0.5 font-medium text-bad-text">
          <ArrowUUpLeftIcon aria-hidden="true" className="size-3" />
          Ditarik
        </span>
      )}
      {m.editedAt && <span>Diedit</span>}
      <time dateTime={new Date(m.sentAt).toISOString()}>{time(m.sentAt, tz)}</time>
    </span>
  );
  return (
    // Bubbles in a run keep a visible gap past their 1px ring; a new run gets 2x that or more.
    <div id={`m${m.id}`} className={clsx("flex scroll-mt-20 flex-col px-2", out ? "items-end" : "items-start", first ? "mt-3" : "mt-1.5")}>
      <div
        className={clsx(
          "bubble-shadow relative flex max-w-[min(85%,34rem)] min-w-0 flex-col gap-1 rounded-lg px-2.5 pt-1.5 pb-1.5 text-base leading-[1.45] text-text md:max-w-[min(75%,34rem)]",
          out ? "bg-bubble-out" : "bg-bubble-in",
          // The first of a run carries the tail, on a square corner.
          first && (out ? "tail-out rounded-tr-none" : "tail-in rounded-tl-none"),
          mediaOnly && "p-1",
          target && "outline-2 outline-offset-2 outline-brand",
        )}
      >
        {sender && first && <span className={clsx("truncate text-xs font-medium text-label", mediaOnly ? "px-2 pt-0.5" : "px-0.5")}>{sender}</span>}
        {m.quoted && (
          <span className="flex flex-col gap-0.5 rounded-md border-l-2 border-inactive bg-tint px-2 py-1 text-sm text-label">
            <span className="text-xs font-medium text-text">{m.quoted.direction === "out" ? "Kamu" : group ? "Anggota" : theirName}</span>
            <span className="line-clamp-3 break-words [overflow-wrap:anywhere]">{m.quoted.body ?? (m.quoted.type ? typeLabel(m.quoted.type) : "Pesan sebelumnya")}</span>
          </span>
        )}
        {m.media && <MediaBlock account={account} chatId={chatId} messageId={m.id} media={m.media} onMedia={(md) => onMedia(m.id, md)} />}
        {m.type === "location" ? (
          <span className="flex items-start gap-1.5 px-0.5">
            <MapPinIcon aria-hidden="true" className="mt-0.5 size-4 shrink-0 text-subtle" />
            <span className="break-words">{m.body}</span>
          </span>
        ) : (
          (m.body || !m.media) && (
            <p className="px-0.5 break-words whitespace-pre-wrap [overflow-wrap:anywhere]">
              {m.body ? <Linkified text={m.body} /> : <span className="text-sm text-subtle italic">{m.revokedAt ? "Isi pesan tidak terekam" : typeLabel(m.type)}</span>}
              {!history && <span aria-hidden="true" className={clsx("inline-block", m.revokedAt ? "w-28" : m.editedAt ? "w-20" : "w-10")} />}
            </p>
          )
        )}
        {!history && meta}
        {!!m.media && !m.body && m.type !== "location" && !overImage && <span aria-hidden="true" className="h-3" />}
        {history && (
          <Collapsible className="flex flex-col gap-1 px-0.5">
            <span className="flex items-center justify-between gap-4">
              <CollapsibleTrigger className="group flex min-h-6 cursor-default items-center gap-1 rounded text-xs text-label outline-none hover:text-text focus-visible:outline-2 focus-visible:outline-brand">
                Versi awal
                <CaretDownIcon aria-hidden="true" className="size-3 transition-transform duration-200 ease-out group-data-open:rotate-180 motion-reduce:transition-none" />
              </CollapsibleTrigger>
              {meta}
            </span>
            <CollapsiblePanel className="disclose w-full">
              <p className="rounded-md bg-recessed px-2 py-1 text-sm break-words whitespace-pre-wrap text-label [overflow-wrap:anywhere]">
                {m.originalBody || "(kosong)"}
              </p>
            </CollapsiblePanel>
          </Collapsible>
        )}
      </div>
      {m.reactions.length > 0 && (
        <span className={clsx("relative z-[1] -mt-1.5 flex flex-wrap gap-1", out ? "pe-2" : "ps-2")} role="group" aria-label="Reaksi">
          {m.reactions.map((r, i) => (
            <Tip key={`${r.emoji}-${r.fromMe}-${r.senderName}-${i}`} label={r.fromMe ? "Kamu" : (r.senderName ?? theirName)}>
              <span
                role="img"
                aria-label={r.emoji}
                tabIndex={0}
                className="rounded-full bg-control px-1.5 text-sm leading-[22px] shadow-[0_0_0_1px_var(--line),var(--shadow-xs)] outline-none focus-visible:outline-2 focus-visible:outline-brand"
              >
                {r.emoji}
              </span>
            </Tip>
          ))}
        </span>
      )}
    </div>
  );
});

/** A text on its way out: the same bubble as a sent one, with a clock until WhatsApp takes it, or why it didn't go. */
export function PendingBubble({ item, tz, first, onRetry, onDismiss }: { item: OutboxItem; tz: string; first: boolean; onRetry: () => void; onDismiss: () => void }) {
  const failed = item.status === "failed";
  return (
    <div className={clsx("rise-in flex flex-col items-end px-2", first ? "mt-3" : "mt-1.5")}>
      <div
        className={clsx(
          "bubble-shadow relative flex max-w-[min(85%,34rem)] min-w-0 flex-col rounded-lg bg-bubble-out px-2.5 py-1.5 text-base leading-[1.45] text-text md:max-w-[min(75%,34rem)]",
          first && "tail-out rounded-tr-none",
          !failed && "opacity-80",
        )}
      >
        <p className="px-0.5 break-words whitespace-pre-wrap [overflow-wrap:anywhere]">
          {item.body}
          <span aria-hidden="true" className="inline-block w-14" />
        </p>
        <span className="absolute right-2.5 bottom-2 flex items-center gap-1 text-2xs leading-none whitespace-nowrap text-bubble-meta tabular-nums">
          <time dateTime={new Date(item.createdAt).toISOString()}>{time(item.createdAt, tz)}</time>
          {failed ? <WarningCircleIcon aria-label="Gagal terkirim" weight="fill" className="size-3.5 text-bad" /> : <ClockIcon aria-label="Mengirim" className="size-3" />}
        </span>
      </div>
      {failed && item.uncertain && (
        <p className="mt-1 flex max-w-[min(85%,34rem)] flex-wrap items-center justify-end gap-x-2 text-xs text-warn-text">
          <span className="text-pretty">Mungkin terkirim. Cek di WhatsApp</span>
          <button type="button" onClick={onDismiss} className="cursor-default rounded text-subtle underline-offset-2 outline-none hover:underline focus-visible:outline-2 focus-visible:outline-brand">
            Tutup
          </button>
        </p>
      )}
      {failed && !item.uncertain && (
        <p className="mt-1 flex max-w-[min(85%,34rem)] flex-wrap items-center justify-end gap-x-2 text-xs text-bad-text">
          <span className="text-pretty">Tidak terkirim</span>
          <button type="button" onClick={onRetry} className="cursor-default rounded font-medium text-link underline-offset-2 outline-none hover:underline focus-visible:outline-2 focus-visible:outline-brand">
            Kirim lagi
          </button>
          <button type="button" onClick={onDismiss} className="cursor-default rounded text-subtle underline-offset-2 outline-none hover:underline focus-visible:outline-2 focus-visible:outline-brand">
            Buang
          </button>
        </p>
      )}
    </div>
  );
}
