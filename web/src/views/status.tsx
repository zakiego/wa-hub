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
import { McpSection } from "../components/connections.tsx";
import { Relink } from "../components/relink.tsx";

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

/** A titled block on the page: the title in a left column on wide screens, its rows on the right. No card around it. */
function Section({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section className="grid gap-x-10 gap-y-2 border-t border-hairline pt-5 lg:grid-cols-[11rem_minmax(0,1fr)]">
      <h2 className="text-sm leading-8 font-[590] text-strong">{title}</h2>
      <div className="min-w-0">{children}</div>
    </section>
  );
}

function Row({ label, children, tone }: { label: ReactNode; children: ReactNode; tone?: "bad" }) {
  return (
    <div className="flex min-h-10 items-center justify-between gap-4 border-t border-hairline py-2 text-sm first:border-t-0">
      <dt className="flex min-w-0 items-center gap-2 text-label">{label}</dt>
      <dd className={clsx("min-w-0 text-right tabular-nums", tone === "bad" ? "font-medium text-bad-text" : "text-text")}>{children}</dd>
    </div>
  );
}

function SyncRow({ label, done, total, doneText }: { label: string; done: number; total: number; doneText: string }) {
  if (total === 0 || done >= total) return <Row label={label}>{doneText}</Row>;
  return (
    <div className="border-t border-hairline py-2.5 text-sm first:border-t-0">
      <Progress value={Math.max(0, done)} max={total} format={(v: number) => `${num(v)} dari ${num(total)}`} className="grid grid-cols-[1fr_auto] items-center gap-x-4 gap-y-2">
        <ProgressLabel className="text-label">{label}</ProgressLabel>
        <ProgressValue className="text-text tabular-nums" />
        <ProgressTrack className="col-span-2 h-1 overflow-hidden rounded-full bg-fill">
          <ProgressIndicator className="h-full rounded-full bg-label transition-[width] duration-200 ease-out motion-reduce:transition-none" />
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
    <div className="flex min-w-0 flex-col gap-1 py-1 sm:px-5 sm:first:pl-0">
      <dt className="text-xs font-medium text-subtle">{label}</dt>
      <dd className="flex min-w-0 items-baseline gap-1.5">
        <span className="truncate text-2xl leading-[30px] font-[590] tracking-[-0.012em] text-strong tabular-nums">{value}</span>
        {hint && <span className="truncate text-xs text-subtle">{hint}</span>}
      </dd>
    </div>
  );
}

const PAGE = "mx-auto flex w-full max-w-[880px] flex-col gap-8 px-4 py-8 md:px-8";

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
          <div className="flex flex-col gap-3">
            <Skeleton className="h-5 w-44" />
            <Skeleton className="w-64" />
          </div>
          <div className="grid grid-cols-2 gap-6 border-t border-hairline pt-5 sm:grid-cols-4">
            {[0, 1, 2, 3].map((i) => (
              <span key={i} className="flex flex-col gap-2.5">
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
  const tone = s.health.ok ? "ok" : s.health.socket === "parked" || stale ? "bad" : "wait";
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
          <div className="flex flex-col gap-1.5">
            <p className="flex flex-wrap items-center gap-x-2 gap-y-1 text-xl leading-7 font-[590] tracking-[-0.012em] text-strong">
              <Icon aria-hidden="true" weight="fill" className={clsx("size-5 shrink-0", tone === "ok" ? "text-ok" : tone === "bad" ? "text-bad" : "text-warn")} />
              {stale && s.health.socket === "open" ? "Tidak ada kabar" : (SOCKET[s.health.socket] ?? s.health.socket)}
            </p>
            {s.health.socketAt && !stale && <p className="text-sm text-subtle tabular-nums">sejak {at(s.health.socketAt)}</p>}
            {reason && <p className={clsx("text-sm break-words", tone === "bad" ? "text-bad-text" : "text-label")}>{reason}</p>}
          </div>

          {s.health.socket !== "open" && <Relink account={account.id} onLinked={reload} />}

          <dl className="grid grid-cols-2 gap-y-4 border-t border-hairline pt-5 sm:grid-cols-4 sm:divide-x sm:divide-hairline">
            <Stat label="Chat" value={compact(t.chats)} hint={t.groups ? `${compact(t.groups)} grup` : undefined} />
            <Stat label="Pesan" value={compact(t.messages)} />
            <Stat label="Kontak" value={compact(t.contacts)} />
            <Stat label="Database" value={bytes(t.dbBytes) || "0 KB"} />
          </dl>

          <Section title="Koneksi">
            <dl>
              <Row label="Nomor">{number ?? "Belum ditautkan"}</Row>
              <Row label="Detak terakhir">{at(beat)}</Row>
              <Row label="Event terakhir">{at(s.health.lastEventAt)}</Row>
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
            <div aria-hidden="true" className="mt-3 mb-2 flex h-1.5 gap-0.5 overflow-hidden rounded-full bg-fill">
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

          <McpSection tz={tz} frame={(children) => <Section title="MCP">{children}</Section>} />
        </div>
      </div>
    </>
  );
}
