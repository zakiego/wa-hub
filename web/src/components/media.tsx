import { Button as BaseButton } from "@ui-sdk/react/button";
import { Dialog, DialogBackdrop, DialogClose, DialogContent, DialogTitle, DialogTrigger } from "@ui-sdk/react/dialog";
import { Slider, SliderControl, SliderIndicator, SliderThumb, SliderTrack } from "@ui-sdk/react/slider";
import {
  CircleNotchIcon,
  ClockIcon,
  DownloadSimpleIcon,
  FileIcon,
  ImageBrokenIcon,
  PauseIcon,
  PlayIcon,
  WarningCircleIcon,
  XIcon,
} from "@phosphor-icons/react";
import { useEffect, useRef, useState, type ReactNode } from "react";
import { api, mediaUrl, post } from "../lib/api.ts";
import { bytes, clock, typeLabel } from "../lib/format.ts";
import type { Media, MediaStatus, Thread } from "../lib/types.ts";
import { Button } from "../ui/button.tsx";

export const Spinner = ({ label }: { label?: string }) => (
  <CircleNotchIcon aria-label={label} aria-hidden={label ? undefined : true} className="size-4 shrink-0 animate-spin motion-reduce:animate-none" />
);

function Notice({ icon, children, action }: { icon: ReactNode; children: ReactNode; action?: ReactNode }) {
  return (
    <span className="flex min-h-8 w-[min(16rem,62vw)] max-w-full items-center gap-2 px-0.5 text-[13px] text-label [&>svg]:size-4 [&>svg]:shrink-0 [&>svg]:text-subtle">
      {icon}
      <span className="min-w-0 flex-1">{children}</span>
      {action}
    </span>
  );
}

const POLL_MS = 2_000;
const POLL_FOR = 90_000;

/** Asks for an on-demand file, then checks its message until the bytes land. */
function useFetchMedia(account: string, chatId: number, messageId: number, media: Media, onStored: (m: Media) => void) {
  const [phase, setPhase] = useState<"idle" | "waiting" | "slow" | "error">("idle");
  const alive = useRef(true);
  useEffect(() => () => void (alive.current = false), []);

  async function start() {
    setPhase("waiting");
    try {
      const res = await post<{ status: MediaStatus }>(`/accounts/${account}/media/${media.id}/fetch`, {});
      const deadline = Date.now() + POLL_FOR;
      let status = res.status;
      while (alive.current && Date.now() < deadline) {
        if (status !== "pending" && status !== "deferred") break;
        await new Promise((r) => setTimeout(r, POLL_MS));
        const page = await api<Thread>(`/accounts/${account}/chats/${chatId}?around=${messageId}&limit=1`);
        const m = page.messages.find((x) => x.id === messageId)?.media;
        if (!m) break;
        status = m.status;
        if (status !== "pending" && status !== "deferred") {
          onStored(m);
          return;
        }
      }
      if (alive.current) setPhase("slow");
    } catch {
      if (alive.current) setPhase("error");
    }
  }
  return { phase, start };
}

function ImageView({ src, ratio, sticker }: { src: string; ratio: number; sticker: boolean }) {
  return (
    <Dialog>
      <DialogTrigger
        aria-label={sticker ? "Buka stiker" : "Buka foto"}
        className="block cursor-zoom-in overflow-hidden rounded-[10px] outline-none focus-visible:outline-2 focus-visible:outline-brand"
        style={{ width: sticker ? "8rem" : `min(100%, ${Math.max(10, Math.min(18 * ratio, 20)).toFixed(2)}rem)` }}
      >
        <img src={src} alt="" loading="lazy" decoding="async" draggable={false} className="fade-in block max-h-[22rem] w-full bg-recessed object-cover" style={{ aspectRatio: String(ratio) }} />
      </DialogTrigger>
      <DialogBackdrop className="fixed inset-0 z-40 bg-black/85 transition-opacity duration-150 data-starting-style:opacity-0 data-ending-style:opacity-0 motion-reduce:transition-none" />
      <DialogContent className="popup fixed inset-0 z-50 flex items-center justify-center p-4 outline-none [--transform-origin:center] md:p-12">
        <DialogTitle className="sr-only">{sticker ? "Stiker" : "Foto"}</DialogTitle>
        <img src={src} alt="" className="max-h-full max-w-full rounded-lg object-contain" />
        <DialogClose
          aria-label="Tutup"
          className="absolute top-[max(1rem,env(safe-area-inset-top))] right-4 flex size-8 items-center justify-center rounded-full bg-white/10 text-white outline-none hover:bg-white/20 focus-visible:outline-2 focus-visible:outline-white"
        >
          <XIcon className="size-4" />
        </DialogClose>
      </DialogContent>
    </Dialog>
  );
}

function AudioPlayer({ src, seconds, voiceNote }: { src: string; seconds: number | null; voiceNote: boolean }) {
  const audio = useRef<HTMLAudioElement>(null);
  const [playing, setPlaying] = useState(false);
  const [at, setAt] = useState(0);
  const [total, setTotal] = useState(seconds ?? 0);
  const name = voiceNote ? "pesan suara" : "audio";
  return (
    <span className="flex w-[min(17rem,62vw)] max-w-full items-center gap-2.5 py-0.5">
      <audio
        ref={audio}
        src={src}
        preload="none"
        onPlay={() => setPlaying(true)}
        onPause={() => setPlaying(false)}
        onEnded={() => {
          setPlaying(false);
          setAt(0);
        }}
        onTimeUpdate={(e) => setAt(e.currentTarget.currentTime)}
        onLoadedMetadata={(e) => Number.isFinite(e.currentTarget.duration) && setTotal(e.currentTarget.duration)}
      />
      <BaseButton
        aria-label={playing ? `Jeda ${name}` : `Putar ${name}`}
        onClick={() => (playing ? audio.current?.pause() : void audio.current?.play())}
        className="flex size-8 shrink-0 cursor-default items-center justify-center rounded-full bg-strong text-canvas outline-none active:scale-[0.97] transition-transform duration-100 ease-out focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-brand"
      >
        {playing ? <PauseIcon weight="fill" className="size-4" /> : <PlayIcon weight="fill" className="size-4 translate-x-px" />}
      </BaseButton>
      <span className="flex min-w-0 flex-1 flex-col gap-1">
        <Slider
          value={at}
          min={0}
          max={Math.max(total, 1)}
          step={0.1}
          onValueChange={(v) => {
            const next = Array.isArray(v) ? (v[0] ?? 0) : (v as number);
            setAt(next);
            if (audio.current) audio.current.currentTime = next;
          }}
        >
          <SliderControl className="flex h-5 cursor-default items-center">
            <SliderTrack className="relative h-1 w-full rounded-full bg-fill">
              <SliderIndicator className="absolute h-full rounded-full bg-label" />
              <SliderThumb
                aria-label={`Posisi ${name}`}
                className="absolute top-1/2 size-3 -translate-x-1/2 -translate-y-1/2 rounded-full bg-strong has-[:focus-visible]:outline-2 has-[:focus-visible]:outline-offset-2 has-[:focus-visible]:outline-brand"
              />
            </SliderTrack>
          </SliderControl>
        </Slider>
        <span className="text-[11px] leading-none text-subtle tabular-nums">
          {playing || at > 0 ? clock(at) : clock(total)}
        </span>
      </span>
    </span>
  );
}

export function MediaBlock({
  account,
  chatId,
  messageId,
  media,
  onMedia,
}: {
  account: string;
  chatId: number;
  messageId: number;
  media: Media;
  onMedia: (m: Media) => void;
}) {
  const label = typeLabel(media.kind === "audio" ? "audio" : media.kind, media.voiceNote);
  const fetcher = useFetchMedia(account, chatId, messageId, media, onMedia);

  if (media.status !== "stored" || !media.objectKey) {
    if (media.status === "deferred" || fetcher.phase !== "idle") {
      const waiting = fetcher.phase === "waiting";
      return (
        <Notice
          icon={waiting ? <Spinner /> : <DownloadSimpleIcon />}
          action={
            !waiting && (
              <Button size="sm" onClick={() => fetcher.start()} aria-label={`Unduh ${label.toLowerCase()}`}>
                {fetcher.phase === "idle" ? "Unduh" : "Coba lagi"}
              </Button>
            )
          }
        >
          <span aria-live="polite">
            {waiting ? "Mengunduh…" : fetcher.phase === "slow" ? `${label} masih antre` : fetcher.phase === "error" ? "Gagal meminta unduhan" : label}
            {fetcher.phase === "idle" && media.bytes ? <span className="text-subtle"> · {bytes(media.bytes)}</span> : null}
          </span>
        </Notice>
      );
    }
    if (media.status === "pending") return <Notice icon={<ClockIcon />}>{label} antre diunduh</Notice>;
    if (media.status === "expired") return <Notice icon={<ClockIcon />}>{label} menunggu dari HP</Notice>;
    if (media.status === "failed") return <Notice icon={<WarningCircleIcon />}>{label} gagal diunduh</Notice>;
    return <Notice icon={<ImageBrokenIcon />}>{label} tidak tersedia lagi</Notice>;
  }

  const src = mediaUrl(account, media.objectKey);
  if (media.kind === "image" || media.kind === "sticker") {
    const ratio = media.width && media.height ? media.width / media.height : 4 / 3;
    return <ImageView src={src} ratio={ratio} sticker={media.kind === "sticker"} />;
  }
  if (media.kind === "video") return <video src={src} controls preload="metadata" className="block max-h-80 w-[min(20rem,70vw)] rounded-[10px] bg-black" />;
  if (media.kind === "audio") return <AudioPlayer src={src} seconds={media.seconds} voiceNote={media.voiceNote} />;
  const ext = media.filename?.split(".").pop()?.toUpperCase() ?? media.mime?.split("/").pop()?.toUpperCase();
  return (
    <BaseButton
      render={<a href={src} download={media.filename ?? undefined} target="_blank" rel="noreferrer" />}
      aria-label={`Unduh ${media.filename ?? "dokumen"}`}
      className="flex min-h-12 w-[min(17rem,62vw)] max-w-full cursor-default items-center gap-2.5 rounded-[10px] bg-tint px-2.5 py-2 text-left outline-none hover:bg-recessed focus-visible:outline-2 focus-visible:outline-brand"
    >
      <FileIcon aria-hidden="true" className="size-5 shrink-0 text-subtle" />
      <span className="flex min-w-0 flex-1 flex-col">
        <span className="truncate text-[13px] font-medium text-text">{media.filename ?? "Dokumen"}</span>
        <span className="truncate text-xs text-subtle">{[ext, bytes(media.bytes)].filter(Boolean).join(" · ")}</span>
      </span>
      <DownloadSimpleIcon aria-hidden="true" className="size-4 shrink-0 text-subtle" />
    </BaseButton>
  );
}
