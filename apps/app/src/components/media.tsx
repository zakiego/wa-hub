import { Button as BaseButton } from "@ui-sdk/react/button";
import { Dialog, DialogBackdrop, DialogClose, DialogContent, DialogTitle, DialogTrigger } from "@ui-sdk/react/dialog";
import { Slider, SliderControl, SliderThumb, SliderTrack } from "@ui-sdk/react/slider";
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
import { clsx } from "clsx";
import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { api, mediaUrl, post } from "../lib/api.ts";
import { bytes, clock, typeLabel } from "../lib/format.ts";
import type { Media, MediaStatus, Thread } from "../lib/types.ts";
import { Button } from "../ui/button.tsx";

export const Spinner = ({ label }: { label?: string }) => (
  <CircleNotchIcon aria-label={label} aria-hidden={label ? undefined : true} className="size-4 shrink-0 animate-spin motion-reduce:animate-none" />
);

function Notice({ icon, children, action }: { icon: ReactNode; children: ReactNode; action?: ReactNode }) {
  return (
    <span className="flex min-h-8 w-[min(16rem,62vw)] max-w-full items-center gap-2 px-0.5 text-sm text-label [&>svg]:size-4 [&>svg]:shrink-0 [&>svg]:text-subtle">
      {icon}
      <span className="min-w-0 flex-1">{children}</span>
      {action}
    </span>
  );
}

/** A voice note's own waveform, when the server sends one (WhatsApp keeps 64 samples per voice note). */
const peaksOf = (media: Media): number[] | null => {
  const w = (media as Media & { waveform?: unknown }).waveform;
  return Array.isArray(w) && w.every((n) => typeof n === "number") ? w : null;
};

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

const BARS = 36;

/** A frac(sin) hash, as ElevenLabs' StaticWaveform seeds its bars: the same media id always draws the same shape. */
const hash = (n: number) => {
  const x = Math.sin(n) * 10_000;
  return x - Math.floor(x);
};

/** Bar heights from 0 to 1: the message's own peaks, resampled to the bar count, or a speech-like shape seeded by the media id. */
function waveBars(seed: number, peaks?: readonly number[] | null): number[] {
  if (peaks && peaks.length > 0) {
    const top = Math.max(...peaks, 1e-6);
    return Array.from({ length: BARS }, (_, i) => {
      const from = Math.floor((i * peaks.length) / BARS);
      const to = Math.max(from + 1, Math.floor(((i + 1) * peaks.length) / BARS));
      const slice = peaks.slice(from, to);
      return Math.max(0.12, Math.max(...slice) / top);
    });
  }
  const raw = Array.from({ length: BARS }, (_, i) => hash(seed * 97 + i + 1));
  // Neighbours averaged, so it rises and falls like a voice rather than noise.
  return raw.map((v, i) => {
    const near = ((raw[i - 1] ?? v) + v * 3 + (raw[i + 1] ?? v)) / 5;
    return 0.15 + near ** 1.6 * 0.85;
  });
}

/** A voice note or audio file: a round play button and a bar waveform that fills as it plays (ElevenLabs' AudioPlayer and Waveform, in plain elements). */
function AudioPlayer({ src, seed, seconds, voiceNote, peaks }: { src: string; seed: number; seconds: number | null; voiceNote: boolean; peaks?: readonly number[] | null }) {
  const audio = useRef<HTMLAudioElement>(null);
  const [playing, setPlaying] = useState(false);
  const [loading, setLoading] = useState(false);
  const [at, setAt] = useState(0);
  const [total, setTotal] = useState(seconds ?? 0);
  const bars = useMemo(() => waveBars(seed, peaks), [seed, peaks]);
  const name = voiceNote ? "pesan suara" : "audio";
  const max = Math.max(total, 1);
  const progress = Math.min(1, at / max);
  return (
    <span className="flex w-[min(17rem,62vw)] max-w-full items-center gap-2.5 py-0.5 pr-0.5">
      <audio
        ref={audio}
        src={src}
        preload="none"
        onPlay={() => setPlaying(true)}
        onPause={() => setPlaying(false)}
        onWaiting={() => setLoading(true)}
        onPlaying={() => setLoading(false)}
        onCanPlay={() => setLoading(false)}
        onError={() => {
          setLoading(false);
          setPlaying(false);
        }}
        onEnded={() => {
          setPlaying(false);
          setAt(0);
        }}
        onTimeUpdate={(e) => setAt(e.currentTarget.currentTime)}
        onLoadedMetadata={(e) => Number.isFinite(e.currentTarget.duration) && setTotal(e.currentTarget.duration)}
      />
      <BaseButton
        aria-label={playing ? `Jeda ${name}` : `Putar ${name}`}
        onClick={() => {
          const el = audio.current;
          if (!el) return;
          if (playing) return el.pause();
          if (el.readyState < 3) setLoading(true);
          void el.play().catch(() => setLoading(false));
        }}
        className="relative flex size-9 shrink-0 cursor-default items-center justify-center rounded-full bg-strong text-canvas shadow-[0_1px_2px_var(--shade)] outline-none transition-transform duration-100 ease-out active:scale-[0.97] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-brand motion-reduce:transition-none"
      >
        {loading ? (
          <Spinner />
        ) : playing ? (
          <PauseIcon aria-hidden="true" weight="fill" className="size-4" />
        ) : (
          <PlayIcon aria-hidden="true" weight="fill" className="size-4 translate-x-px" />
        )}
      </BaseButton>
      <span className="flex min-w-0 flex-1 flex-col gap-1">
        <Slider
          value={at}
          min={0}
          max={max}
          step={1}
          format={(v) => `${clock(v)} dari ${clock(total)}`}
          onValueChange={(v) => {
            const next = Array.isArray(v) ? (v[0] ?? 0) : (v as number);
            setAt(next);
            if (audio.current) audio.current.currentTime = next;
          }}
        >
          <SliderControl className="flex h-7 cursor-default items-center">
            <SliderTrack className="relative flex h-full w-full items-center justify-between">
              {bars.map((h, i) => (
                <span
                  key={i}
                  aria-hidden="true"
                  className={clsx(
                    "w-[3px] min-w-px shrink rounded-full bg-strong transition-opacity duration-150 ease-out motion-reduce:transition-none",
                    (i + 0.5) / bars.length <= progress ? "opacity-90" : "opacity-25",
                  )}
                  style={{ height: `${Math.round(h * 100)}%` }}
                />
              ))}
              <SliderThumb
                aria-label={`Posisi ${name}`}
                className={clsx(
                  "absolute top-1/2 size-2.5 -translate-x-1/2 -translate-y-1/2 rounded-full bg-strong transition-opacity duration-150 ease-out has-[:focus-visible]:opacity-100 has-[:focus-visible]:outline-2 has-[:focus-visible]:outline-offset-2 has-[:focus-visible]:outline-brand motion-reduce:transition-none",
                  at > 0 || playing ? "opacity-100" : "opacity-0",
                )}
              />
            </SliderTrack>
          </SliderControl>
        </Slider>
        <span className="text-2xs leading-none text-bubble-meta tabular-nums">{playing || at > 0 ? clock(at) : clock(total)}</span>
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
  if (media.kind === "audio") return <AudioPlayer src={src} seed={media.id} seconds={media.seconds} voiceNote={media.voiceNote} peaks={peaksOf(media)} />;
  const ext = media.filename?.split(".").pop()?.toUpperCase() ?? media.mime?.split("/").pop()?.toUpperCase();
  return (
    <BaseButton
      render={<a href={src} download={media.filename ?? undefined} target="_blank" rel="noreferrer" />}
      aria-label={`Unduh ${media.filename ?? "dokumen"}`}
      className="flex min-h-12 w-[min(17rem,62vw)] max-w-full cursor-default items-center gap-2.5 rounded-[10px] bg-tint px-2.5 py-2 text-left outline-none hover:bg-recessed focus-visible:outline-2 focus-visible:outline-brand"
    >
      <FileIcon aria-hidden="true" className="size-5 shrink-0 text-subtle" />
      <span className="flex min-w-0 flex-1 flex-col">
        <span className="truncate text-sm font-medium text-text">{media.filename ?? "Dokumen"}</span>
        <span className="truncate text-xs text-subtle">{[ext, bytes(media.bytes)].filter(Boolean).join(" · ")}</span>
      </span>
      <DownloadSimpleIcon aria-hidden="true" className="size-4 shrink-0 text-subtle" />
    </BaseButton>
  );
}
