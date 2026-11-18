import { Progress, ProgressIndicator, ProgressLabel, ProgressTrack, ProgressValue } from "@ui-sdk/react/progress";
import { CheckCircleIcon, PauseCircleIcon, PulseIcon, WarningCircleIcon, XCircleIcon } from "@phosphor-icons/react";
import { clsx } from "clsx";
import type { ReactNode } from "react";
import { useResource } from "../lib/api.ts";
import { bytes, compact, num, stamp, waNumber, zoneLabel } from "../lib/format.ts";
import type { Account, Status } from "../lib/types.ts";
import { Button } from "../ui/button.tsx";
import { Empty, Skeleton } from "../ui/misc.tsx";
import { PageHeader } from "../ui/page.tsx";
import { statusPath } from "../lib/paths.ts";

const SOCKET: Record<string, string> = {
  open: "Tersambung",
  connecting: "Menyambung",
  closed: "Terputus, mencoba lagi",
  parked: "Berhenti, perlu ditautkan ulang",
  disconnected: "Belum pernah tersambung",
  unknown: "Belum ada kabar",
};
const HISTORY: Record<string, string> = { pending: "Belum mulai", running: "Berjalan", done: "Selesai" };
const MEDIA_POLICY: Record<string, string> = { all: "Unduh semua", "on-demand": "Unduh saat dibuka", none: "Tidak diunduh" };

function Card({ title, children, className }: { title?: string; children: ReactNode; className?: string }) {
  return (
    <section className={clsx("rounded-lg bg-surface ring-edge", className)}>
      {title && <h2 className="border-b border-hairline px-5 py-3 text-[13px] font-[590] text-strong">{title}</h2>}
      {children}
    </section>
  );
}

function Row({ label, children, tone }: { label: string; children: ReactNode; tone?: "bad" }) {
  return (
    <div className="flex min-h-11 items-center justify-between gap-4 border-t border-hairline px-5 py-2.5 text-[13px] first:border-t-0">
      <dt className="text-label">{label}</dt>
      <dd className={clsx("min-w-0 text-right tabular-nums", tone === "bad" ? "font-medium text-bad-text" : "text-text")}>{children}</dd>
    </div>
  );
}

function SyncRow({ label, done, total, doneText }: { label: string; done: number; total: number; doneText: string }) {
  if (total === 0 || done >= total) return <Row label={label}>{doneText}</Row>;
  return (
    <div className="border-t border-hairline px-5 py-3 first:border-t-0">
      <Progress value={Math.max(0, done)} max={total} format={(v: number) => `${num(v)} dari ${num(total)}`} className="grid grid-cols-[1fr_auto] items-center gap-x-4 gap-y-2">
        <ProgressLabel className="text-label">{label}</ProgressLabel>
        <ProgressValue className="text-text tabular-nums" />
        <ProgressTrack className="col-span-2 h-1.5 overflow-hidden rounded-full bg-fill">
          <ProgressIndicator className="h-full rounded-full bg-brand transition-[width] duration-200 ease-out motion-reduce:transition-none" />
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

function Tile({ label, value, hint }: { label: string; value: string; hint?: string }) {
  return (
    <div className="flex min-w-0 flex-col gap-1 bg-surface px-5 py-4">
      <span className="text-xs font-[510] text-subtle">{label}</span>
      <span className="truncate text-2xl leading-[30px] font-[590] tracking-[-0.012em] text-strong tabular-nums">{value}</span>
      {hint && <span className="truncate text-xs text-subtle">{hint}</span>}
    </div>
  );
}

export function StatusView({ account }: { account: Account }) {
  const res = useResource<Status>(statusPath(account.id), { poll: 30_000 });
  const s = res.data;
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
        <div aria-busy="true" aria-label="Memuat status" className="mx-auto flex w-full max-w-[1100px] flex-col gap-4 px-4 py-6 md:px-8">
          <div className="flex h-28 flex-col justify-center gap-3 rounded-lg bg-surface px-5 ring-edge">
            <Skeleton className="h-4 w-48" />
            <Skeleton className="w-64" />
          </div>
        </div>
      </>
    );
  }

  const now = s.health.now;
  const at = (t: number | null) => (t ? stamp(t, now, tz) : "–");
  const beat = Math.max(s.health.heartbeatAt ?? 0, s.health.socketAt ?? 0) || null;
  const stale = s.health.stale && beat != null;
  const tone = s.health.ok ? "ok" : s.health.socket === "parked" || stale ? "bad" : "wait";
  const Icon = tone === "ok" ? CheckCircleIcon : tone === "bad" ? (s.health.socket === "parked" ? XCircleIcon : WarningCircleIcon) : PauseCircleIcon;
  const reason = s.health.detail ?? s.account.statusReason ?? (stale ? "Tidak ada detak lebih dari 15 menit" : null);
  const t = s.totals;
  const avatars = t.avatarsStored + t.avatarsNone + t.avatarsPending;
  const mediaTotal = MEDIA.reduce((n, m) => n + s.media[m.key], 0);
  const p = s.policy;

  return (
    <>
    <PageHeader title="Status" icon={<PulseIcon />} />
    <div className="min-h-0 flex-1 overflow-y-auto">
      <div className="mx-auto flex max-w-[1100px] flex-col gap-4 px-4 py-6 md:px-8">

        <Card>
          <div className="flex flex-col gap-1 px-5 pt-4 pb-4">
            <p className="flex flex-wrap items-center gap-x-2 gap-y-1 text-[15px] font-[590] text-strong">
              <Icon aria-hidden="true" weight="fill" className={clsx("size-[18px] shrink-0", tone === "ok" ? "text-ok" : tone === "bad" ? "text-bad" : "text-warn")} />
              {stale && s.health.socket === "open" ? "Tidak ada kabar" : (SOCKET[s.health.socket] ?? s.health.socket)}
              {s.health.socketAt && !stale && <span className="text-sm font-normal text-label">sejak {at(s.health.socketAt)}</span>}
            </p>
            {reason && <p className="text-[13px] break-words text-label">{reason}</p>}
          </div>
          <dl className="border-t border-hairline text-sm">
            <Row label="Nomor">{waNumber(s.account.meWaId) ?? "Belum ditautkan"}</Row>
            <Row label="Detak terakhir">{at(beat)}</Row>
            <Row label="Event terakhir">{at(s.health.lastEventAt)}</Row>
          </dl>
        </Card>

        <div className="grid grid-cols-2 gap-px overflow-hidden rounded-lg bg-hairline ring-edge md:grid-cols-4">
          <Tile label="Chat" value={compact(t.chats)} hint={t.groups ? `${compact(t.groups)} grup` : undefined} />
          <Tile label="Pesan" value={compact(t.messages)} />
          <Tile label="Kontak" value={compact(t.contacts)} />
          <Tile label="Database" value={bytes(t.dbBytes) || "0 KB"} />
        </div>

        <div className="grid gap-4 lg:grid-cols-2">
          <Card title="Sinkronisasi">
            <dl className="text-sm">
              <Row label="Riwayat awal">
                {HISTORY[s.account.historySync] ?? s.account.historySync} · {num(s.account.historyMessages)} pesan
              </Row>
              <SyncRow label="Tarik riwayat" done={t.chats - t.backfillPending} total={t.chats} doneText="Selesai" />
              <SyncRow label="Foto profil" done={avatars - t.avatarsPending} total={avatars} doneText="Selesai" />
              <Row label="Event gagal diproses" tone={t.rawErrors > 0 ? "bad" : undefined}>
                {num(t.rawErrors)}
              </Row>
            </dl>
          </Card>

          <Card title="Media">
            <div className="flex flex-col gap-4 px-5 py-4">
              <div aria-hidden="true" className="flex h-2 gap-0.5 overflow-hidden rounded-full bg-fill">
                {mediaTotal > 0 && MEDIA.map((m) => (s.media[m.key] > 0 ? <span key={m.key} className={clsx("h-full min-w-1", m.color)} style={{ flexGrow: s.media[m.key] }} /> : null))}
              </div>
              <dl className="grid grid-cols-2 gap-x-6 gap-y-3 sm:grid-cols-3">
                {MEDIA.map((m) => (
                  <div key={m.key} className="flex min-w-0 flex-col gap-0.5">
                    <dt className="flex items-center gap-1.5 text-[13px] text-label">
                      <span aria-hidden="true" className={clsx("size-2 shrink-0 rounded-[2px]", m.color)} />
                      {m.label}
                    </dt>
                    <dd className={clsx("text-base font-medium tabular-nums", m.key === "failed" && s.media.failed > 0 ? "text-bad-text" : "text-text")}>
                      {num(s.media[m.key])}
                    </dd>
                  </div>
                ))}
              </dl>
            </div>
          </Card>
        </div>

        <Card title="Aturan">
          <dl className="text-sm">
            <Row label="Zona waktu">{zoneLabel(p.timezone)}</Row>
            <Row label="Media">{MEDIA_POLICY[p.media] ?? p.media}</Row>
            <Row label="Grup">{p.groups ? "Disimpan" : "Tidak disimpan"}</Row>
            <Row label="Jam tenang">
              {String(p.quietHours.from).padStart(2, "0")}.00–{String(p.quietHours.until).padStart(2, "0")}.00
            </Row>
          </dl>
        </Card>
      </div>
    </div>
    </>
  );
}
