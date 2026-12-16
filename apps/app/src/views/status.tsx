import { Progress, ProgressIndicator, ProgressLabel, ProgressTrack, ProgressValue } from "@ui-sdk/react/progress";
import { CheckCircleIcon, PauseCircleIcon, PulseIcon, WarningCircleIcon, XCircleIcon } from "@phosphor-icons/react";
import { clsx } from "clsx";
import { useCallback, type ReactNode } from "react";
import { useResource } from "../lib/api.ts";
import { bytes, compact, num, stamp, waNumber, zoneLabel } from "../lib/format.ts";
import type { Account, Status } from "../lib/types.ts";
import { Button } from "../ui/button.tsx";
import { Empty, Skeleton } from "../ui/misc.tsx";
import { PageHeader } from "../ui/page.tsx";
import { statusPath } from "../lib/paths.ts";
import { Relink } from "../components/relink.tsx";

const SOCKET: Record<string, string> = {
  open: "Tersambung",
  connecting: "Menyambung",
  closed: "Terputus, mencoba lagi",
  parked: "Perlu ditautkan",
  disconnected: "Belum pernah tersambung",
  unknown: "Belum ada kabar",
};
const HISTORY: Record<string, string> = { pending: "Belum mulai", running: "Berjalan", done: "Selesai" };
const MEDIA_POLICY: Record<string, string> = { all: "Unduh semua", "on-demand": "Unduh saat dibuka", none: "Tidak diunduh" };

const CARD = "rounded-2xl bg-control card-edge";

/** A settings-style card: its title on top, then rows with the label on the left and the value on the right. */
function Section({ title, children, className }: { title: string; children: ReactNode; className?: string }) {
  return (
    <section aria-labelledby={`status-${title}`} className={clsx("flex min-w-0 flex-col px-5 pt-4 pb-1.5", CARD, className)}>
      <h2 id={`status-${title}`} className="pb-1.5 text-sm font-semibold text-strong">
        {title}
      </h2>
      {children}
    </section>
  );
}

function Row({ label, children, tone }: { label: ReactNode; children: ReactNode; tone?: "bad" }) {
  return (
    <div className="flex min-h-11 items-center justify-between gap-4 border-t border-hairline py-2.5 text-sm">
      <dt className="flex min-w-0 items-center gap-2 text-subtle">{label}</dt>
      <dd className={clsx("min-w-0 text-right break-words tabular-nums", tone === "bad" ? "font-medium text-bad-text" : "text-text")}>{children}</dd>
    </div>
  );
}

function SyncRow({ label, done, total, doneText }: { label: string; done: number; total: number; doneText: string }) {
  if (total === 0 || done >= total) return <Row label={label}>{doneText}</Row>;
  return (
    <div className="border-t border-hairline py-3 text-sm">
      <Progress value={Math.max(0, done)} max={total} format={(v: number) => `${num(v)} dari ${num(total)}`} className="grid grid-cols-[1fr_auto] items-center gap-x-4 gap-y-2.5">
        <ProgressLabel className="text-subtle">{label}</ProgressLabel>
        <ProgressValue className="text-text tabular-nums" />
        <ProgressTrack className="col-span-2 h-1 overflow-hidden rounded-full bg-recessed">
          <ProgressIndicator className="h-full rounded-full bg-strong transition-[width] duration-200 ease-out motion-reduce:transition-none" />
        </ProgressTrack>
      </Progress>
    </div>
  );
}

const MEDIA = [
  { key: "stored", label: "Tersimpan", color: "bg-ok" },
  { key: "pending", label: "Antre", color: "bg-warn" },
  { key: "deferred", label: "Belum diunduh", color: "bg-label" },
  { key: "placeholder", label: "Tidak tersedia", color: "bg-inactive" },
  { key: "failed", label: "Gagal", color: "bg-bad" },
] as const;

function Stat({ label, value, hint }: { label: string; value: string; hint?: string }) {
  return (
    <div className={clsx("flex min-w-0 flex-col gap-1 p-4 sm:p-5", CARD)}>
      <dt className="truncate text-xs font-medium text-subtle">{label}</dt>
      <dd className="flex min-w-0 items-baseline gap-1.5">
        <span className="truncate text-2xl leading-[30px] font-semibold tracking-[-0.02em] text-strong tabular-nums">{value}</span>
        {hint && <span className="truncate text-xs text-subtle">{hint}</span>}
      </dd>
    </div>
  );
}

const TONE = {
  ok: { tile: "bg-ok-tint text-ok", text: "text-label" },
  bad: { tile: "bg-bad-tint text-bad", text: "text-bad-text" },
  wait: { tile: "bg-warn-tint text-warn", text: "text-label" },
} as const;

const PAGE = "mx-auto flex w-full max-w-[1100px] flex-col gap-5 px-4 py-6 md:px-8 md:py-8";

export function StatusView({ account }: { account: Account }) {
  const res = useResource<Status>(statusPath(account.id), { poll: 30_000 });
  const s = res.data;
  const reload = useCallback(() => void res.reload(), [res.reload]);
  const tz = account.policy.timezone;

  if (!s) {
    if (res.error) {
      return (
        <>
          <PageHeader title="Status" icon={<PulseIcon />} />
          <Empty icon={<WarningCircleIcon />} action={<Button onClick={() => res.reload()}>Coba lagi</Button>}>
            {res.error.message}
          </Empty>
        </>
      );
    }
    return (
      <>
        <PageHeader title="Status" icon={<PulseIcon />} />
        <div aria-busy="true" aria-label="Memuat status" className={PAGE}>
          <div className={clsx("flex items-center gap-4 p-5", CARD)}>
            <span className="skeleton size-12 shrink-0 rounded-xl" />
            <span className="flex flex-col gap-3">
              <Skeleton className="h-4 w-40" />
              <Skeleton className="w-24" />
            </span>
          </div>
          <div className="grid grid-cols-2 gap-4 sm:grid-cols-4 sm:gap-5">
            {[0, 1, 2, 3].map((i) => (
              <span key={i} className={clsx("flex h-[92px] flex-col gap-3 p-5", CARD)}>
                <Skeleton className="w-14" />
                <Skeleton className="h-5 w-20" />
              </span>
            ))}
          </div>
        </div>
      </>
    );
  }

  const now = s.health.now;
  const at = (t: number | null) => (t ? stamp(t, now, tz) : "–");
  const beat = Math.max(s.health.heartbeatAt ?? 0, s.health.socketAt ?? 0) || null;
  const stale = s.health.stale && beat != null;
  const tone = s.health.ok ? "ok" : stale && s.health.socket !== "parked" ? "bad" : "wait";
  const Icon = tone === "ok" ? CheckCircleIcon : tone === "bad" ? (s.health.socket === "parked" ? XCircleIcon : WarningCircleIcon) : PauseCircleIcon;
  const reason = s.health.detail ?? s.account.statusReason ?? (stale ? "Tidak ada detak lebih dari 15 menit" : null);
  const t = s.totals;
  const avatars = t.avatarsStored + t.avatarsNone + t.avatarsPending;
  const mediaTotal = MEDIA.reduce((n, m) => n + s.media[m.key], 0);
  const p = s.policy;
  const number = waNumber(s.account.meWaId);

  return (
    <>
      <PageHeader title="Status" icon={<PulseIcon />} />
      <div className="min-h-0 flex-1 overflow-y-auto">
        <div className={PAGE}>
          <section aria-label="Koneksi WhatsApp" className={clsx("flex items-start gap-4 p-5", CARD)}>
            <span aria-hidden="true" className={clsx("flex size-12 shrink-0 items-center justify-center rounded-xl", TONE[tone].tile)}>
              <Icon weight="fill" className="size-6" />
            </span>
            <div className="flex min-w-0 flex-col gap-0.5 self-center">
              <p className="text-xl leading-7 font-semibold tracking-[-0.015em] text-strong text-balance">
                {stale && s.health.socket === "open" ? "Tidak ada kabar" : (SOCKET[s.health.socket] ?? s.health.socket)}
              </p>
              {s.health.socketAt && !stale && <p className="text-sm text-subtle tabular-nums">sejak {at(s.health.socketAt)}</p>}
              {reason && <p className={clsx("mt-1 text-sm [overflow-wrap:anywhere]", TONE[tone].text)}>{reason}</p>}
            </div>
          </section>

          {s.health.socket !== "open" && <Relink account={account.id} onLinked={reload} />}

          <dl aria-label="Jumlah" className="grid grid-cols-2 gap-4 sm:grid-cols-4 sm:gap-5">
            <Stat label="Chat" value={compact(t.chats)} hint={t.groups ? `${compact(t.groups)} grup` : undefined} />
            <Stat label="Pesan" value={compact(t.messages)} />
            <Stat label="Kontak" value={compact(t.contacts)} />
            <Stat label="Database" value={bytes(t.dbBytes) || "0 KB"} />
          </dl>

          {/* Two balanced columns on wider screens; each card stays whole. */}
          <div className="-mb-5 gap-5 md:columns-2 [&>section]:mb-5 [&>section]:break-inside-avoid">
            <Section title="WhatsApp">
              <dl>
                <Row label="Nomor">{number ?? "Belum ditautkan"}</Row>
                <Row label="Terakhir aktif">{at(beat)}</Row>
                <Row label="Pesan terakhir">{at(s.health.lastEventAt)}</Row>
              </dl>
            </Section>

            <Section title="Sinkronisasi">
              <dl>
                <Row label="Riwayat awal">
                  {HISTORY[s.account.historySync] ?? s.account.historySync} · {num(s.account.historyMessages)} pesan
                </Row>
                <SyncRow label="Tarik riwayat" done={t.chats - t.backfillPending} total={t.chats} doneText="Selesai" />
                <SyncRow label="Foto profil" done={avatars - t.avatarsPending} total={avatars} doneText="Selesai" />
                <Row label="Event gagal diproses" tone={t.rawErrors > 0 ? "bad" : undefined}>
                  {num(t.rawErrors)}
                </Row>
              </dl>
            </Section>

            <Section title="Media">
              <div aria-hidden="true" className="mb-3 flex h-1.5 gap-0.5 overflow-hidden rounded-full bg-recessed">
                {mediaTotal > 0 && MEDIA.map((m) => (s.media[m.key] > 0 ? <span key={m.key} className={clsx("h-full min-w-1", m.color)} style={{ flexGrow: s.media[m.key] }} /> : null))}
              </div>
              <dl>
                {MEDIA.map((m) => (
                  <Row
                    key={m.key}
                    tone={m.key === "failed" && s.media.failed > 0 ? "bad" : undefined}
                    label={
                      <>
                        <span aria-hidden="true" className={clsx("size-2 shrink-0 rounded-full", m.color)} />
                        {m.label}
                      </>
                    }
                  >
                    {num(s.media[m.key])}
                  </Row>
                ))}
              </dl>
            </Section>

            <Section title="Aturan">
              <dl>
                <Row label="Zona waktu">{zoneLabel(p.timezone)}</Row>
                <Row label="Media">{MEDIA_POLICY[p.media] ?? p.media}</Row>
                <Row label="Grup">{p.groups ? "Disimpan" : "Tidak disimpan"}</Row>
                <Row label="Jam tenang">
                  {String(p.quietHours.from).padStart(2, "0")}.00–{String(p.quietHours.until).padStart(2, "0")}.00
                </Row>
              </dl>
            </Section>
          </div>
        </div>
      </div>
    </>
  );
}
