import { Collapsible, CollapsiblePanel, CollapsibleTrigger } from "@ui-sdk/react/collapsible";
import { ArrowUUpLeftIcon, CaretDownIcon, InfoIcon, MapPinIcon } from "@phosphor-icons/react";
import { clsx } from "clsx";
import { Fragment, memo } from "react";
import { time, typeLabel } from "../lib/format.ts";
import type { Media, Message } from "../lib/types.ts";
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
    <p id={`m${m.id}`} className="mx-auto my-2 flex w-fit max-w-[85%] scroll-mt-20 items-start gap-1.5 rounded-lg bg-recessed px-2.5 py-1 text-xs leading-5 text-label">
      <InfoIcon aria-hidden="true" className="mt-0.5 size-3.5 shrink-0" />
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
  theirName: string;
  target: boolean;
  onMedia: (messageId: number, media: Media) => void;
};

export const Bubble = memo(function Bubble({ m, account, chatId, tz, group, first, theirName, target, onMedia }: BubbleProps) {
  const out = m.direction === "out";
  const mediaOnly = !!m.media && !m.body && m.type !== "location";
  const overImage = mediaOnly && m.media?.status === "stored" && (m.media.kind === "image" || m.media.kind === "video");
  const sender = group && !out ? m.senderName : null;
  return (
    <div id={`m${m.id}`} className={clsx("flex scroll-mt-20 flex-col", out ? "items-end" : "items-start", first ? "mt-3" : "mt-1")}>
      <div
        className={clsx(
          "relative flex max-w-[min(85%,34rem)] min-w-0 flex-col gap-1 rounded-2xl px-2.5 pt-1.5 pb-1 text-[14.5px] leading-snug text-text md:max-w-[min(72%,34rem)]",
          out ? "bg-bubble-out" : "bg-surface shadow-[0_0_0_1px_var(--line)]",
          first && (out ? "rounded-tr-md" : "rounded-tl-md"),
          mediaOnly && "p-1",
          target && "outline-2 outline-offset-2 outline-brand",
        )}
      >
        {sender && first && <span className="truncate px-0.5 text-xs font-medium text-label">{sender}</span>}
        {m.quoted && (
          <span className="flex flex-col gap-0.5 rounded-md border-l-2 border-inactive bg-recessed px-2 py-1 text-[13px] text-label">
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
              {m.body ? <Linkified text={m.body} /> : <span className="text-[13px] text-subtle italic">{m.revokedAt ? "Isi pesan tidak terekam" : typeLabel(m.type)}</span>}
              <span aria-hidden="true" className={clsx("inline-block", m.revokedAt ? "w-28" : m.editedAt ? "w-20" : "w-10")} />
            </p>
          )
        )}
        <span
          className={clsx(
            "absolute right-2 flex items-center gap-1 text-[11px] leading-none whitespace-nowrap tabular-nums",
            overImage ? "bottom-2 rounded-full bg-black/45 px-1.5 py-1 text-white" : "bottom-1.5 text-subtle",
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
        {mediaOnly && !overImage && <span aria-hidden="true" className="h-3" />}
        {m.editedAt && m.originalBody != null && (
          <Collapsible className="flex flex-col items-start gap-1 px-0.5 pb-4">
            <CollapsibleTrigger className="group flex min-h-6 cursor-default items-center gap-1 rounded text-xs text-label outline-none hover:text-text focus-visible:outline-2 focus-visible:outline-brand">
              Versi awal
              <CaretDownIcon aria-hidden="true" className="size-3 transition-transform duration-200 ease-out group-data-open:rotate-180 motion-reduce:transition-none" />
            </CollapsibleTrigger>
            <CollapsiblePanel className="disclose w-full">
              <p className="rounded-md bg-recessed px-2 py-1 text-[13px] break-words whitespace-pre-wrap text-label [overflow-wrap:anywhere]">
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
                className="rounded-full bg-surface px-1.5 text-sm leading-6 shadow-[0_0_0_1px_var(--line),var(--shadow-xs)] outline-none focus-visible:outline-2 focus-visible:outline-brand"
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
