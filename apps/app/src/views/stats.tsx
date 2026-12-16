import { Button as BaseButton } from "@ui-sdk/react/button";
import { SegmentedControl, SegmentedControlIndicator, SegmentedControlItem } from "@ui-sdk/react/segmented-control";
import { Toggle } from "@ui-sdk/react/toggle";
import { ArrowDownIcon, ArrowRightIcon, ArrowUpIcon, ChartBarIcon, ChartLineUpIcon, DownloadSimpleIcon, HourglassMediumIcon, WarningCircleIcon } from "@phosphor-icons/react";
import NumberFlow from "@number-flow/react";
import { clsx } from "clsx";
import { useState, type ReactNode } from "react";
import { ChartCard, Sparkline, TimeChart, type Series } from "../components/charts.tsx";
import { useResource } from "../lib/api.ts";
import { useMediaQuery } from "../lib/hooks.ts";
import { compact, duration, num, zoneLabel } from "../lib/format.ts";
import { STAT_RANGES, statsPath, type StatRange } from "../lib/paths.ts";
import { href, linkClick, navigate } from "../lib/router.ts";
import type { Account, DaySeries, Stats } from "../lib/types.ts";
import { Button, IconButton } from "../ui/button.tsx";
import { Empty, Skeleton } from "../ui/misc.tsx";
import { PageHeader } from "../ui/page.tsx";

const MESSAGES: Series[] = [
  { key: "in", label: "Masuk", color: "var(--chart-in)" },
  { key: "out", label: "Balasan", color: "var(--chart-out)" },
];
const REPLY: Series[] = [{ key: "minutes", label: "Median", color: "var(--chart-in)" }];
const NEW_CHATS: Series[] = [{ key: "newChats", label: "Chat baru", color: "var(--chart-new)" }];

const utc = (opts: Intl.DateTimeFormatOptions) => new Intl.DateTimeFormat("id-ID", { ...opts, timeZone: "UTC" });
const shortFmt = utc({ day: "numeric", month: "short" });
const longFmt = utc({ weekday: "long", day: "numeric", month: "long" });
const shortDay = (day: string) => shortFmt.format(new Date(`${day}T00:00:00Z`));
const longDay = (day: string) => longFmt.format(new Date(`${day}T00:00:00Z`));
const hour = (h: number) => `${String(h).padStart(2, "0")}.00`;
const minutesTick = (m: number) => (m >= 60 ? `${Math.round((m / 60) * 10) / 10} j`.replace(".", ",") : `${Math.round(m)} m`);
// Reply time gridlines land on whole hours once the chart reaches an hour.
const minuteTicks = (max: number) => {
  if (max < 60) return [];
  const step = 60 * Math.max(1, Math.ceil(max / 60 / 4));
  return Array.from({ length: Math.ceil(max / step) + 1 }, (_, i) => i * step);
};
const rangeLabel = (d: number) => (d === 1 ? "Hari ini" : `${d} hari`);

type Good = "up" | "down" | null;

function Delta({ change, good }: { change: { now: number; before: number } | null; good: Good }) {
  if (change == null || change.before === 0) return <span className="h-4" />;
  const pct = ((change.now - change.before) / change.before) * 100;
  if (Math.abs(pct) < 0.5) return <span className="text-xs text-subtle">Sama</span>;
  const up = pct > 0;
  const tone = good == null ? "text-subtle" : up === (good === "up") ? "text-ok-text" : "text-bad-text";
  return (
    <span className={clsx("flex items-center gap-0.5 text-xs font-medium tabular-nums", tone)}>
      {up ? <ArrowUpIcon aria-hidden="true" weight="bold" className="size-3 rotate-45" /> : <ArrowDownIcon aria-hidden="true" weight="bold" className="size-3 -rotate-45" />}
      <span className="sr-only">{up ? "naik" : "turun"} </span>
      {Math.abs(pct).toLocaleString("id-ID", { maximumFractionDigits: Math.abs(pct) < 10 ? 1 : 0 })}%
      <span className="sr-only"> dari periode sebelumnya</span>
    </span>
  );
}

const CARD = "rounded-2xl bg-control card-edge";

/** One headline number: its label, the value with its change, and a small trend under it. */
function Kpi({ label, children, delta, spark, color }: { label: string; children: ReactNode; delta: ReactNode; spark: Array<number | null>; color: string }) {
  return (
    <div className={clsx("flex min-w-0 flex-col gap-1 p-4 sm:p-5", CARD)}>
      <span className="truncate text-xs font-medium text-subtle">{label}</span>
      <span className="truncate text-2xl leading-[30px] font-semibold tracking-[-0.02em] text-strong tabular-nums">{children}</span>
      <span className="flex min-h-4 min-w-0 items-center">{delta}</span>
      <Sparkline values={spark} color={color} className="mt-2 h-8 w-full" />
    </div>
  );
}

function Count({ value }: { value: number }) {
  return <NumberFlow value={value} locales="id-ID" format={value >= 10_000 ? { notation: "compact", maximumFractionDigits: 1 } : undefined} />;
}

function Duration({ ms }: { ms: number | null }) {
  if (ms == null) return <>–</>;
  const mins = ms / 60_000;
  return Math.round(mins) < 60 ? (
    <NumberFlow value={Math.round(mins)} locales="id-ID" suffix=" mnt" />
  ) : (
    <NumberFlow value={mins / 60} locales="id-ID" format={{ maximumFractionDigits: 1 }} suffix=" j" />
  );
}

function Legend({ series, hidden, onToggle, totals }: { series: Series[]; hidden: Set<string>; onToggle: (key: string) => void; totals: Record<string, number> }) {
  return (
    <div role="group" aria-label="Tampilkan seri" className="-mr-2 flex flex-wrap gap-0.5">
      {series.map((s) => (
        <Toggle
          key={s.key}
          pressed={!hidden.has(s.key)}
          onPressedChange={() => onToggle(s.key)}
          className="flex h-7 cursor-default items-center gap-1.5 rounded-full px-2.5 text-xs text-subtle outline-none transition-opacity duration-150 ease-out hover:bg-tint focus-visible:outline-2 focus-visible:outline-brand data-[pressed]:text-label motion-reduce:transition-none [&:not([data-pressed])_[data-dot]]:opacity-40 [&:not([data-pressed])]:line-through"
        >
          <span aria-hidden="true" data-dot className="size-2 rounded-full" style={{ background: s.color }} />
          {s.label}
          <span className="font-semibold text-strong tabular-nums">{num(totals[s.key] ?? 0)}</span>
        </Toggle>
      ))}
    </div>
  );
}

type SortKey = "day" | "in" | "out" | "newChats" | "medianResponseMs";
const COLUMNS: Array<{ key: SortKey; label: string }> = [
  { key: "day", label: "Hari" },
  { key: "in", label: "Masuk" },
  { key: "out", label: "Balasan" },
  { key: "newChats", label: "Chat baru" },
  { key: "medianResponseMs", label: "Median balas" },
];

function DayTable({ series }: { series: DaySeries[] }) {
  const [sort, setSort] = useState<{ key: SortKey; desc: boolean }>({ key: "day", desc: true });
  const rows = [...series].sort((a, b) => {
    const av = a[sort.key];
    const bv = b[sort.key];
    const c = av == null ? (bv == null ? 0 : -1) : bv == null ? 1 : av < bv ? -1 : av > bv ? 1 : 0;
    return sort.desc ? -c : c;
  });
  return (
    <section aria-labelledby="per-hari" className={clsx("overflow-hidden", CARD)}>
      <h2 id="per-hari" className="px-4 pt-4 pb-3 text-sm font-semibold text-strong md:px-5 md:pt-5">
        Per hari
      </h2>
      <div className="overflow-x-auto md:max-h-[26rem] md:overflow-y-auto">
        <table className="w-full text-sm tabular-nums">
          <thead className="z-[1] bg-surface text-left text-xs text-subtle shadow-[0_1px_0_var(--hairline)] md:sticky md:top-0">
            <tr>
              {COLUMNS.map((c, i) => {
                const active = sort.key === c.key;
                const Icon = active && !sort.desc ? ArrowUpIcon : ArrowDownIcon;
                return (
                  <th key={c.key} aria-sort={active ? (sort.desc ? "descending" : "ascending") : "none"} className={clsx("px-2 py-1.5 font-medium md:px-3", i > 0 && "text-right")}>
                    <BaseButton
                      onClick={() => setSort((s) => ({ key: c.key, desc: s.key === c.key ? !s.desc : true }))}
                      className={clsx(
                        "inline-flex h-7 cursor-default items-center gap-1 rounded-full px-2 whitespace-nowrap outline-none hover:bg-tint hover:text-text focus-visible:outline-2 focus-visible:outline-brand",
                        active && "text-text",
                        i > 0 && "flex-row-reverse",
                      )}
                    >
                      {c.label}
                      <Icon aria-hidden="true" className={clsx("size-3", active ? "opacity-100" : "opacity-0")} />
                    </BaseButton>
                  </th>
                );
              })}
            </tr>
          </thead>
          <tbody>
            {rows.map((d) => (
              <tr key={d.day} className="border-t border-hairline first:border-t-0 hover:bg-elevated">
                <td className="px-3 py-2.5 whitespace-nowrap text-label md:px-5">{shortDay(d.day)}</td>
                <td className="px-3 py-2.5 text-right text-text md:px-5">{num(d.in)}</td>
                <td className="px-3 py-2.5 text-right text-text md:px-5">{num(d.out)}</td>
                <td className="px-3 py-2.5 text-right text-text md:px-5">{num(d.newChats)}</td>
                <td className="px-3 py-2.5 text-right whitespace-nowrap text-text md:px-5">{duration(d.medianResponseMs)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </section>
  );
}

function downloadCsv(account: string, stats: Stats) {
  const lines = [
    "day,in,out,new_chats,median_response_minutes,responses",
    ...stats.series.map((d) => [d.day, d.in, d.out, d.newChats, d.medianResponseMs == null ? "" : Math.round(d.medianResponseMs / 60_000), d.responses].join(",")),
  ];
  const url = URL.createObjectURL(new Blob([lines.join("\n") + "\n"], { type: "text/csv" }));
  const a = Object.assign(document.createElement("a"), { href: url, download: `wa-hub-${account}-${stats.days}d.csv` });
  a.click();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}

export function StatsView({ account, params }: { account: Account; params: URLSearchParams }) {
  const raw = Number(params.get("days"));
  const days: StatRange = (STAT_RANGES as readonly number[]).includes(raw) ? (raw as StatRange) : 30;
  const res = useResource<Stats>(statsPath(account.id, days));
  const wide = useResource<Stats>(days > 1 ? statsPath(account.id, Math.min(days * 2, 180)) : null);
  const [hidden, setHidden] = useState<Set<string>>(new Set());
  const stats = res.data;
  const stale = res.loading && stats != null && stats.days !== days;

  const t = stats?.totals;
  const series = stats?.series ?? [];
  // Today is still running, so compare whole days only: the last N-1 days against the N-1 before them.
  const whole = days > 1 && wide.data?.days === Math.min(days * 2, 180) ? wide.data.series.slice(0, -1) : null;
  const span = whole ? Math.min(days - 1, Math.floor(whole.length / 2)) : 0;
  const change = (key: "in" | "out" | "newChats") => {
    if (!whole || span < 1) return null;
    const sum = (rows: DaySeries[]) => rows.reduce((n, d) => n + d[key], 0);
    return { now: sum(whole.slice(-span)), before: sum(whole.slice(-2 * span, -span)) };
  };
  const empty = t != null && t.in + t.out === 0;
  const reply = series.map((d) => ({ day: d.day, minutes: d.medianResponseMs == null ? null : d.medianResponseMs / 60_000 }));
  const anyReply = reply.some((r) => r.minutes != null);
  const anyNew = series.some((d) => d.newChats > 0);
  const shown = MESSAGES.filter((s) => !hidden.has(s.key));

  const toggle = (key: string) =>
    setHidden((h) => {
      const next = new Set(h);
      if (next.has(key)) next.delete(key);
      else if (MESSAGES.length - next.size > 1) next.add(key);
      return next;
    });

  // On a phone the header has room for the title only, so the range gets its own full-width row under it.
  const wideHeader = useMediaQuery("(min-width: 768px)");
  const range = (
    <SegmentedControl
      aria-label="Rentang"
      value={String(days)}
      onValueChange={(v) => v && navigate(href(account.id, "stats", { days: v === "30" ? null : v }), { replace: true })}
      className="relative isolate flex h-8 rounded-full bg-tint p-[3px] max-md:h-9 max-md:w-full"
    >
      <SegmentedControlIndicator className="absolute top-(--segmented-control-indicator-top) left-0 -z-10 h-(--segmented-control-indicator-height) w-(--segmented-control-indicator-width) translate-x-(--segmented-control-indicator-left) rounded-full bg-control shadow-[0_0_0_1px_var(--line),var(--shadow-xs)] transition-[translate,width] duration-200 ease-out motion-reduce:transition-none" />
      {STAT_RANGES.map((d) => (
        <SegmentedControlItem
          key={d}
          value={String(d)}
          className="h-[26px] cursor-default rounded-full px-3 text-xs font-medium whitespace-nowrap text-subtle outline-none transition-colors duration-150 hover:text-text focus-visible:outline-2 focus-visible:outline-brand data-checked:text-strong motion-reduce:transition-none max-md:h-[30px] max-md:flex-1 max-md:px-1 max-md:text-sm"
        >
          {rangeLabel(d)}
        </SegmentedControlItem>
      ))}
    </SegmentedControl>
  );

  return (
    <>
      <PageHeader title="Statistik" icon={<ChartLineUpIcon />}>
        {wideHeader && range}
        <IconButton aria-label="Unduh CSV" disabled={!stats} onClick={() => stats && downloadCsv(account.id, stats)}>
          <DownloadSimpleIcon />
        </IconButton>
      </PageHeader>

      {!wideHeader && <div className="shrink-0 border-b border-hairline px-4 py-3">{range}</div>}
      <div className="min-h-0 flex-1 overflow-y-auto">
        <div className="mx-auto flex max-w-[1100px] flex-col gap-5 px-4 pt-4 pb-8 md:px-8 md:py-8">
          {res.error && !stats && (
            <Empty icon={<WarningCircleIcon />} action={<Button onClick={() => res.reload()}>Coba lagi</Button>}>
              {res.error.message}
            </Empty>
          )}

          {!stats && !res.error && (
            <div aria-busy="true" aria-label="Memuat statistik" className="flex flex-col gap-5">
              <div className="grid grid-cols-2 gap-4 sm:gap-5 lg:grid-cols-4">
                {[0, 1, 2, 3].map((i) => (
                  <div key={i} className={clsx("flex h-[136px] flex-col gap-3 p-5", CARD)}>
                    <Skeleton className="w-16" />
                    <Skeleton className="h-5 w-20" />
                  </div>
                ))}
              </div>
              <div className={clsx("h-[316px]", CARD)} />
            </div>
          )}

          {stats && t && (
            <div aria-busy={stale} className={clsx("flex flex-col gap-5 transition-opacity duration-150", stale && "opacity-60")}>
              <section aria-label="Ringkasan" className="grid grid-cols-2 gap-4 sm:gap-5 lg:grid-cols-4">
                <Kpi label="Pesan masuk" delta={<Delta change={change("in")} good={null} />} spark={series.map((d) => d.in)} color="var(--chart-in)">
                  <Count value={t.in} />
                </Kpi>
                <Kpi label="Balasan" delta={<Delta change={change("out")} good="up" />} spark={series.map((d) => d.out)} color="var(--chart-out)">
                  <Count value={t.out} />
                </Kpi>
                <Kpi
                  label="Chat baru"
                  delta={stats.historyPending > 0 ? <span className="truncate text-xs text-subtle">+{num(stats.historyPending)} belum pasti</span> : <Delta change={change("newChats")} good="up" />}
                  spark={series.map((d) => d.newChats)}
                  color="var(--chart-new)"
                >
                  <Count value={t.newChats} />
                </Kpi>
                <Kpi
                  label="Median balas"
                  delta={<span className="truncate text-xs text-subtle">{t.responses > 0 ? `dari ${num(t.responses)} balasan` : ""}</span>}
                  spark={reply.map((r) => r.minutes)}
                  color="var(--chart-in)"
                >
                  <Duration ms={t.medianResponseMs} />
                </Kpi>
              </section>

              {t.waitingOver2h > 0 && (
                <BaseButton
                  render={<a href={href(account.id, "", { tab: "unanswered", late: 1 })} />}
                  onClick={linkClick}
                  className="group flex cursor-default items-center gap-3 rounded-xl bg-warn-tint px-4 py-3 text-sm text-label outline-none focus-visible:outline-2 focus-visible:outline-brand"
                >
                  <HourglassMediumIcon aria-hidden="true" weight="fill" className="size-4 shrink-0 text-warn" />
                  <span className="min-w-0 flex-1">
                    <span className="font-semibold text-strong tabular-nums">{num(t.waitingOver2h)}</span> chat menunggu lebih dari 2 jam
                  </span>
                  <ArrowRightIcon aria-hidden="true" className="size-4 shrink-0 text-warn-text transition-transform duration-150 ease-out group-hover:translate-x-0.5 motion-reduce:transition-none" />
                </BaseButton>
              )}

              <ChartCard title="Pesan per hari" aside={!empty && <Legend series={MESSAGES} hidden={hidden} onToggle={toggle} totals={{ in: t.in, out: t.out }} />}>
                {empty ? (
                  <Empty icon={<ChartBarIcon />}>{days === 1 ? "Belum ada pesan hari ini" : `Belum ada pesan dalam ${days} hari terakhir`}</Empty>
                ) : (
                  <TimeChart
                    data={series}
                    series={shown}
                    kind={series.length > 1 ? "area" : "bar"}
                    format={(v) => num(v ?? 0)}
                    tick={compact}
                    dayLabel={shortDay}
                    longDayLabel={longDay}
                    label={`Pesan per hari: ${num(t.in)} masuk, ${num(t.out)} balasan`}
                  />
                )}
              </ChartCard>

              <div className="grid gap-5 lg:grid-cols-2">
                <ChartCard
                  title="Median waktu balas"
                  aside={
                    <span className="text-xs text-subtle">
                      Jam kerja {hour(stats.businessHours.open)}–{hour(stats.businessHours.close)} {zoneLabel(stats.businessHours.tz)}
                    </span>
                  }
                >
                  {anyReply ? (
                    <TimeChart
                      data={reply}
                      series={REPLY}
                      height={200}
                      format={(v) => duration(v == null ? null : v * 60_000)}
                      tick={minutesTick}
                      ticks={minuteTicks}
                      dayLabel={shortDay}
                      longDayLabel={longDay}
                      label={`Median waktu balas: ${duration(t.medianResponseMs)}`}
                    />
                  ) : (
                    <Empty icon={<ChartBarIcon />}>Belum ada balasan di rentang ini</Empty>
                  )}
                </ChartCard>
                <ChartCard title="Chat baru per hari">
                  {anyNew ? (
                    <TimeChart
                      data={series}
                      series={NEW_CHATS}
                      kind="bar"
                      height={200}
                      format={(v) => num(v ?? 0)}
                      tick={compact}
                      dayLabel={shortDay}
                      longDayLabel={longDay}
                      label={`Chat baru: ${num(t.newChats)}`}
                    />
                  ) : (
                    <Empty icon={<ChartBarIcon />}>Belum ada chat baru di rentang ini</Empty>
                  )}
                </ChartCard>
              </div>

              <DayTable series={series} />
            </div>
          )}
        </div>
      </div>
    </>
  );
}
