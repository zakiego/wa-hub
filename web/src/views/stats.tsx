import { Collapsible, CollapsiblePanel, CollapsibleTrigger } from "@ui-sdk/react/collapsible";
import { SegmentedControl, SegmentedControlIndicator, SegmentedControlItem } from "@ui-sdk/react/segmented-control";
import { CaretDownIcon, ChartBarIcon, HourglassMediumIcon, WarningCircleIcon } from "@phosphor-icons/react";
import { clsx } from "clsx";
import type { ReactNode } from "react";
import { Bar, BarChart, CartesianGrid, Line, LineChart, ResponsiveContainer, Tooltip, XAxis, YAxis, type TooltipContentProps } from "recharts";
import { useResource } from "../lib/api.ts";
import { compact, duration, num, zoneLabel } from "../lib/format.ts";
import { href, linkClick, navigate } from "../lib/router.ts";
import type { Account, Stats } from "../lib/types.ts";
import { Button } from "../ui/button.tsx";
import { Empty, Skeleton } from "../ui/misc.tsx";

const RANGES = [1, 7, 30, 90] as const;
type Range = (typeof RANGES)[number];
const SERIES = [
  { key: "in", label: "Masuk", color: "var(--chart-in)" },
  { key: "out", label: "Balasan", color: "var(--chart-out)" },
] as const;

const shortDay = (day: string) =>
  new Intl.DateTimeFormat("id-ID", { day: "numeric", month: "short", timeZone: "UTC" }).format(new Date(`${day}T00:00:00Z`));
const longDay = (day: string) =>
  new Intl.DateTimeFormat("id-ID", { weekday: "long", day: "numeric", month: "long", timeZone: "UTC" }).format(new Date(`${day}T00:00:00Z`));
const hour = (h: number) => `${String(h).padStart(2, "0")}.00`;

function Kpi({ label, value, hint }: { label: string; value: string; hint?: ReactNode }) {
  return (
    <div className="flex min-w-0 flex-col gap-1 rounded-lg bg-surface px-4 pt-3 pb-3.5 ring-edge">
      <span className="truncate text-xs font-medium text-label">{label}</span>
      <span className="truncate text-2xl leading-[30px] font-semibold text-strong tabular-nums">{value}</span>
      {hint && <span className="truncate text-xs text-subtle">{hint}</span>}
    </div>
  );
}

function ChartCard({ title, legend, children }: { title: string; legend?: ReactNode; children: ReactNode }) {
  return (
    <section className="flex flex-col gap-4 rounded-lg bg-surface p-4 ring-edge md:p-5">
      <div className="flex flex-wrap items-baseline justify-between gap-x-4 gap-y-1">
        <h2 className="text-sm font-semibold text-strong">{title}</h2>
        {legend}
      </div>
      {children}
    </section>
  );
}

function Tip({ active, payload, label, unit }: TooltipContentProps<number, string> & { unit?: "duration" }) {
  if (!active || !payload?.length) return null;
  return (
    <div className="min-w-36 rounded-lg bg-control p-2 text-xs shadow-[0_0_0_1px_var(--line),var(--shadow-lg)]">
      <p className="mb-1 font-semibold text-text">{longDay(String(label))}</p>
      {payload.map((p) => (
        <p key={String(p.dataKey)} className="flex items-center gap-2 text-label">
          <span aria-hidden="true" className="size-2 rounded-full" style={{ background: p.color }} />
          <span className="flex-1">{p.name}</span>
          <span className="font-semibold text-text tabular-nums">{unit === "duration" ? duration(p.value == null ? null : Number(p.value) * 60_000) : num(Number(p.value))}</span>
        </p>
      ))}
    </div>
  );
}

const axis = { fontSize: 11, fill: "var(--subtle)" };

export function StatsView({ account, params }: { account: Account; params: URLSearchParams }) {
  const raw = Number(params.get("days"));
  const days: Range = (RANGES as readonly number[]).includes(raw) ? (raw as Range) : 30;
  const res = useResource<Stats>(`/accounts/${account.id}/stats?days=${days}`);
  const stats = res.data;
  const stale = res.loading && stats != null && stats.days !== days;

  const t = stats?.totals;
  const series = stats?.series ?? [];
  const empty = t != null && t.in + t.out === 0;
  const response = series.map((d) => ({ day: d.day, minutes: d.medianResponseMs == null ? null : d.medianResponseMs / 60_000 }));
  const anyResponse = response.some((r) => r.minutes != null);

  return (
    <div className="min-h-0 flex-1 overflow-y-auto">
      <div className="mx-auto flex max-w-[1100px] flex-col gap-6 px-4 py-6 md:px-8 md:py-8">
        <div className="flex flex-wrap items-end justify-between gap-4">
          <div className="flex flex-col gap-1">
            <h1 className="text-xl font-semibold text-strong max-lg:sr-only">Statistik</h1>
            {stats && (
              <p className="text-[13px] text-label">
                Jam kerja {hour(stats.businessHours.open)}–{hour(stats.businessHours.close)} {zoneLabel(stats.businessHours.tz)}
              </p>
            )}
          </div>
          <SegmentedControl
            aria-label="Rentang"
            value={String(days)}
            onValueChange={(v) => v && navigate(href(account.id, "stats", { days: v === "30" ? null : v }), { replace: true })}
            className="relative isolate flex h-9 rounded-lg bg-recessed p-0.5 shadow-[0_0_0_1px_var(--hairline)] max-sm:w-full"
          >
            <SegmentedControlIndicator className="absolute top-(--segmented-control-indicator-top) left-0 -z-10 h-(--segmented-control-indicator-height) w-(--segmented-control-indicator-width) translate-x-(--segmented-control-indicator-left) rounded-md bg-surface shadow-[0_0_0_1px_var(--line),0_1px_3px_#0000001a] transition-[translate,width] duration-200 ease-[cubic-bezier(.4,0,.2,1)] motion-reduce:transition-none" />
            {RANGES.map((d) => (
              <SegmentedControlItem
                key={d}
                value={String(d)}
                className="h-8 flex-1 cursor-default rounded-md px-3 text-[13px] font-medium whitespace-nowrap text-subtle outline-none hover:text-text focus-visible:outline-2 focus-visible:outline-brand data-checked:text-strong sm:flex-none"
              >
                {d === 1 ? "Hari ini" : `${d} hari`}
              </SegmentedControlItem>
            ))}
          </SegmentedControl>
        </div>

        {res.error && !stats && (
          <Empty icon={<WarningCircleIcon />} action={<Button onClick={() => res.reload()}>Coba lagi</Button>}>
            {res.error.message}
          </Empty>
        )}

        {!stats && !res.error && (
          <div aria-busy="true" aria-label="Memuat statistik" className="flex flex-col gap-4">
            <div className="grid grid-cols-2 gap-3 md:grid-cols-4">
              {[0, 1, 2, 3].map((i) => (
                <div key={i} className="flex h-[84px] flex-col justify-center gap-3 rounded-lg bg-surface px-4 ring-edge">
                  <Skeleton className="w-16" />
                  <Skeleton className="h-5 w-20" />
                </div>
              ))}
            </div>
            <div className="h-72 rounded-lg bg-surface ring-edge" />
          </div>
        )}

        {stats && t && (
          <div aria-busy={stale} className={clsx("flex flex-col gap-4 transition-opacity duration-150", stale && "opacity-60")}>
            <div className="grid grid-cols-2 gap-3 md:grid-cols-4">
              <Kpi label="Pesan masuk" value={num(t.in)} />
              <Kpi label="Balasan" value={num(t.out)} />
              <Kpi label="Chat baru" value={num(t.newChats)} hint={stats.historyPending > 0 ? `+${num(stats.historyPending)} belum pasti` : undefined} />
              <Kpi label="Median balas" value={duration(t.medianResponseMs)} hint={t.responses > 0 ? `${num(t.responses)} balasan` : undefined} />
            </div>

            <a
              href={href(account.id)}
              onClick={linkClick}
              className="flex w-fit items-center gap-1.5 rounded text-[13px] text-label outline-none hover:text-text focus-visible:outline-2 focus-visible:outline-brand"
            >
              <HourglassMediumIcon aria-hidden="true" weight="fill" className={clsx("size-4", t.waitingOver2h > 0 ? "text-warn" : "text-subtle")} />
              <span>
                <span className="font-medium text-text tabular-nums">{num(t.waitingOver2h)}</span> chat menunggu lebih dari 2 jam
              </span>
            </a>

            <ChartCard
              title="Pesan per hari"
              legend={
                !empty && (
                  <ul className="flex gap-4 text-xs text-label">
                    {SERIES.map((s) => (
                      <li key={s.key} className="flex items-center gap-1.5">
                        <span aria-hidden="true" className="size-2 rounded-full" style={{ background: s.color }} />
                        {s.label}
                        <span className="font-medium text-text tabular-nums">{num(t[s.key])}</span>
                      </li>
                    ))}
                  </ul>
                )
              }
            >
              {empty ? (
                <Empty icon={<ChartBarIcon />}>Belum ada pesan di rentang ini</Empty>
              ) : (
                <div role="img" aria-label={`Pesan per hari: ${num(t.in)} masuk, ${num(t.out)} balasan`} className="h-60 w-full">
                  <ResponsiveContainer width="100%" height="100%">
                    <BarChart data={series} barGap={2} barCategoryGap={series.length > 40 ? "15%" : "25%"} margin={{ top: 4, right: 0, bottom: 0, left: -8 }}>
                      <CartesianGrid vertical={false} stroke="var(--hairline)" strokeDasharray="3 3" />
                      <XAxis dataKey="day" tickFormatter={shortDay} tick={axis} tickLine={false} axisLine={false} minTickGap={24} />
                      <YAxis allowDecimals={false} tick={axis} tickLine={false} axisLine={false} width={44} tickFormatter={compact} />
                      <Tooltip cursor={{ fill: "var(--tint)" }} isAnimationActive={false} content={(p) => <Tip {...(p as TooltipContentProps<number, string>)} />} />
                      {SERIES.map((s) => (
                        <Bar key={s.key} dataKey={s.key} name={s.label} fill={s.color} radius={[4, 4, 0, 0]} maxBarSize={28} isAnimationActive={false} />
                      ))}
                    </BarChart>
                  </ResponsiveContainer>
                </div>
              )}
            </ChartCard>

            <ChartCard title="Median waktu balas per hari">
              {anyResponse ? (
                <div role="img" aria-label={`Median waktu balas: ${duration(t.medianResponseMs)}`} className="h-52 w-full">
                  <ResponsiveContainer width="100%" height="100%">
                    <LineChart data={response} margin={{ top: 8, right: 8, bottom: 0, left: -12 }}>
                      <CartesianGrid vertical={false} stroke="var(--hairline)" strokeDasharray="3 3" />
                      <XAxis dataKey="day" tickFormatter={shortDay} tick={axis} tickLine={false} axisLine={false} minTickGap={24} />
                      <YAxis tick={axis} tickLine={false} axisLine={false} width={48} tickFormatter={(m: number) => (m >= 60 ? `${Math.round(m / 60)} j` : `${Math.round(m)} m`)} />
                      <Tooltip cursor={{ stroke: "var(--inactive)" }} isAnimationActive={false} content={(p) => <Tip {...(p as TooltipContentProps<number, string>)} unit="duration" />} />
                      <Line dataKey="minutes" name="Median" stroke="var(--chart-in)" strokeWidth={2} dot={{ r: 3, strokeWidth: 0, fill: "var(--chart-in)" }} activeDot={{ r: 4, stroke: "var(--base)", strokeWidth: 2 }} connectNulls isAnimationActive={false} />
                    </LineChart>
                  </ResponsiveContainer>
                </div>
              ) : (
                <Empty icon={<ChartBarIcon />}>Belum ada balasan di rentang ini</Empty>
              )}
            </ChartCard>

            <Collapsible>
              <CollapsibleTrigger className="group flex h-8 cursor-default items-center gap-1 rounded-md text-[13px] font-medium text-label outline-none hover:text-text focus-visible:outline-2 focus-visible:outline-brand">
                Tabel per hari
                <CaretDownIcon aria-hidden="true" className="size-3.5 transition-transform duration-200 group-data-open:rotate-180 motion-reduce:transition-none" />
              </CollapsibleTrigger>
              <CollapsiblePanel className="disclose">
                <div className="mt-2 overflow-x-auto rounded-lg bg-surface ring-edge">
                  <table className="w-full text-sm tabular-nums">
                    <thead className="bg-canvas text-left text-[13px] text-subtle">
                      <tr>
                        <th className="px-4 py-2.5 font-medium">Hari</th>
                        <th className="px-4 py-2.5 text-right font-medium">Masuk</th>
                        <th className="px-4 py-2.5 text-right font-medium">Balasan</th>
                        <th className="px-4 py-2.5 text-right font-medium">Chat baru</th>
                        <th className="px-4 py-2.5 text-right font-medium">Median balas</th>
                      </tr>
                    </thead>
                    <tbody>
                      {[...series].reverse().map((d) => (
                        <tr key={d.day} className="border-t border-hairline">
                          <td className="px-4 py-2.5 whitespace-nowrap">{shortDay(d.day)}</td>
                          <td className="px-4 py-2.5 text-right">{num(d.in)}</td>
                          <td className="px-4 py-2.5 text-right">{num(d.out)}</td>
                          <td className="px-4 py-2.5 text-right">{num(d.newChats)}</td>
                          <td className="px-4 py-2.5 text-right whitespace-nowrap">{duration(d.medianResponseMs)}</td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              </CollapsiblePanel>
            </Collapsible>
          </div>
        )}
      </div>
    </div>
  );
}
