import { curveMonotoneX } from "@visx/curve";
import { LinearGradient } from "@visx/gradient";
import { useParentSize } from "@visx/responsive";
import { scaleBand, scaleLinear } from "@visx/scale";
import { AreaClosed, BarRounded, LinePath } from "@visx/shape";
import { clsx } from "clsx";
import { useId, useState, type PointerEvent, type ReactNode } from "react";

export type Series = { key: string; label: string; color: string };
export type Row = { day: string } & Record<string, number | null | string>;

const M = { top: 12, right: 8, bottom: 26, left: 40 };
const value = (r: Row, key: string) => (typeof r[key] === "number" ? (r[key] as number) : null);
const svgId = (raw: string) => raw.replace(/[^a-zA-Z0-9_-]/g, "");

/**
 * A daily time series as areas or grouped bars, drawn with visx. The last day is still
 * running, so its line segment is dashed.
 */
export function TimeChart({
  data,
  series,
  kind = "area",
  height = 240,
  format,
  tick,
  ticks,
  dayLabel,
  longDayLabel,
  label,
}: {
  data: Row[];
  series: Series[];
  kind?: "area" | "bar";
  height?: number;
  format: (v: number | null) => string;
  tick: (v: number) => string;
  // Gridline values for a data maximum when round numbers read badly (minutes shown as hours); [] keeps the default.
  ticks?: (max: number) => number[];
  dayLabel: (day: string) => string;
  longDayLabel: (day: string) => string;
  label: string;
}) {
  const { parentRef, width } = useParentSize({ debounceTime: 30, initialSize: { width: 0, height } });
  const [hover, setHover] = useState<number | null>(null);
  const uid = svgId(useId());
  const w = Math.max(0, width - M.left - M.right);
  const h = height - M.top - M.bottom;
  const n = data.length;

  const max = Math.max(1, ...data.flatMap((r) => series.map((s) => value(r, s.key) ?? 0)));
  const own = ticks?.(max);
  const custom = own && own.length > 1 ? own : null;
  const y = custom ? scaleLinear<number>({ domain: [0, Math.max(...custom)], range: [h, 0] }) : scaleLinear<number>({ domain: [0, max], range: [h, 0], nice: 4 });
  const yTicks = custom ?? y.ticks(4);

  const xLine = scaleLinear<number>({ domain: [0, Math.max(1, n - 1)], range: [0, w] });
  const band = scaleBand<string>({ domain: data.map((r) => r.day), range: [0, w], paddingInner: n > 40 ? 0.2 : 0.35, paddingOuter: 0.15 });
  const inner = scaleBand<string>({ domain: series.map((s) => s.key), range: [0, band.bandwidth()], padding: series.length > 1 ? 0.12 : 0 });
  const cx = (i: number) => (kind === "bar" ? (band(data[i]!.day) ?? 0) + band.bandwidth() / 2 : n === 1 ? w / 2 : xLine(i));

  const step = Math.max(1, Math.ceil(n / Math.max(2, Math.floor(w / 76))));
  const xTicks = data.map((_, i) => i).filter((i) => (n - 1 - i) % step === 0);

  const onMove = (e: PointerEvent<SVGRectElement>) => {
    const px = e.clientX - e.currentTarget.getBoundingClientRect().left;
    const first = band(data[0]?.day ?? "") ?? 0;
    const i = kind === "bar" ? Math.floor((px - first + (band.step() * band.paddingInner()) / 2) / band.step()) : Math.round(xLine.invert(px));
    setHover(n === 0 ? null : Math.min(n - 1, Math.max(0, i)));
  };

  const hovered = hover != null ? data[hover] : undefined;
  const flip = hover != null && cx(hover) > w / 2;

  return (
    <div ref={parentRef} className="relative w-full select-none" style={{ height }}>
      {width > 0 && (
        <svg role="img" aria-label={label} width={width} height={height} className="block overflow-visible">
          <defs>
            {series.map((s) => (
              <LinearGradient key={s.key} id={`${uid}-${s.key}`} from={s.color} to={s.color} fromOpacity={0.16} toOpacity={0} />
            ))}
          </defs>
          <g transform={`translate(${M.left},${M.top})`}>
            {yTicks.map((t) => (
              <g key={t} transform={`translate(0,${y(t)})`}>
                <line x1={0} x2={w} stroke="var(--hairline)" strokeDasharray={t === 0 ? undefined : "2 4"} />
                <text x={-10} dy="0.32em" textAnchor="end" className="fill-subtle text-[11px] tabular-nums">
                  {tick(t)}
                </text>
              </g>
            ))}
            {xTicks.map((i) => (
              <text key={data[i]!.day} x={cx(i)} y={h + 18} textAnchor={i === n - 1 && kind === "area" && n > 1 ? "end" : "middle"} className="fill-subtle text-[11px]">
                {dayLabel(data[i]!.day)}
              </text>
            ))}

            {hover != null && kind === "area" && <line x1={cx(hover)} x2={cx(hover)} y1={0} y2={h} stroke="var(--inactive)" />}
            {hover != null && kind === "bar" && (
              <rect x={(band(data[hover]!.day) ?? 0) - band.step() * band.paddingInner() * 0.5} width={band.step()} y={0} height={h} rx={4} fill="var(--tint)" />
            )}

            {kind === "area" &&
              series.map((s) => {
                const pts = data.map((r, i) => ({ i, v: value(r, s.key) }));
                const defined = (p: { v: number | null }) => p.v != null;
                const solid = n > 1 ? pts.slice(0, -1) : pts;
                const tail = n > 1 ? pts.slice(-2) : [];
                return (
                  <g key={s.key}>
                    <AreaClosed data={pts} x={(p) => cx(p.i)} y={(p) => y(p.v ?? 0)} yScale={y} defined={defined} curve={curveMonotoneX} fill={`url(#${uid}-${s.key})`} />
                    <LinePath data={solid} x={(p) => cx(p.i)} y={(p) => y(p.v ?? 0)} defined={defined} curve={curveMonotoneX} stroke={s.color} strokeWidth={2} strokeLinecap="round" fill="none" />
                    {tail.length === 2 && (
                      <LinePath data={tail} x={(p) => cx(p.i)} y={(p) => y(p.v ?? 0)} defined={defined} curve={curveMonotoneX} stroke={s.color} strokeWidth={2} strokeDasharray="3 4" strokeLinecap="round" fill="none" />
                    )}
                    {pts.map((p, i) =>
                      p.v != null && pts[i - 1]?.v == null && pts[i + 1]?.v == null ? <circle key={p.i} cx={cx(p.i)} cy={y(p.v)} r={2.5} fill={s.color} /> : null,
                    )}
                    {hover != null && value(data[hover]!, s.key) != null && (
                      <circle cx={cx(hover)} cy={y(value(data[hover]!, s.key)!)} r={4} fill={s.color} stroke="var(--base)" strokeWidth={2} />
                    )}
                  </g>
                );
              })}

            {kind === "bar" &&
              data.map((r) => (
                <g key={r.day} transform={`translate(${band(r.day) ?? 0},0)`}>
                  {series.map((s) => {
                    const v = value(r, s.key) ?? 0;
                    const bh = Math.max(v > 0 ? 2 : 0, h - y(v));
                    return <BarRounded key={s.key} x={inner(s.key) ?? 0} y={h - bh} width={inner.bandwidth()} height={bh} radius={Math.min(3, inner.bandwidth() / 2)} top fill={s.color} />;
                  })}
                </g>
              ))}

            <rect width={w} height={h} fill="transparent" onPointerDown={onMove} onPointerMove={onMove} onPointerLeave={() => setHover(null)} />
          </g>
        </svg>
      )}
      {hovered && hover != null && (
        <div
          aria-hidden="true"
          data-flip={flip || undefined}
          className="pointer-events-none absolute top-1 z-10 min-w-40 translate-x-3 rounded-lg bg-control p-2.5 text-xs shadow-[0_0_0_1px_var(--line),var(--shadow-lg)] data-flip:-translate-x-[calc(100%+12px)]"
          style={{ left: M.left + cx(hover) }}
        >
          <p className="mb-1.5 font-[590] text-strong">{longDayLabel(hovered.day)}</p>
          {series.map((s) => (
            <p key={s.key} className="flex items-center gap-2 py-0.5 text-label">
              <span className="size-2 rounded-full" style={{ background: s.color }} />
              <span className="flex-1">{s.label}</span>
              <span className="font-[590] text-text tabular-nums">{format(value(hovered, s.key))}</span>
            </p>
          ))}
        </div>
      )}
    </div>
  );
}

/** A small trend under a number: no axes, no grid, it stretches to its box. */
export function Sparkline({ values, color, className }: { values: Array<number | null>; color: string; className?: string }) {
  const uid = svgId(useId());
  if (values.length < 2 || values.every((v) => v == null || v === 0)) return <div aria-hidden="true" className={className} />;
  const W = 100;
  const H = 32;
  const max = Math.max(1, ...values.map((v) => v ?? 0));
  const x = scaleLinear<number>({ domain: [0, values.length - 1], range: [0, W] });
  const y = scaleLinear<number>({ domain: [0, max], range: [H - 1.5, 1.5] });
  const pts = values.map((v, i) => ({ i, v: v ?? 0 }));
  return (
    <svg aria-hidden="true" viewBox={`0 0 ${W} ${H}`} preserveAspectRatio="none" className={clsx("block", className)}>
      <LinearGradient id={uid} from={color} to={color} fromOpacity={0.14} toOpacity={0} />
      <AreaClosed data={pts} x={(p) => x(p.i)} y={(p) => y(p.v)} yScale={y} curve={curveMonotoneX} fill={`url(#${uid})`} />
      <LinePath data={pts} x={(p) => x(p.i)} y={(p) => y(p.v)} curve={curveMonotoneX} stroke={color} strokeWidth={1.5} vectorEffect="non-scaling-stroke" fill="none" />
    </svg>
  );
}

export function ChartCard({ title, aside, children, className }: { title: string; aside?: ReactNode; children: ReactNode; className?: string }) {
  return (
    <section className={clsx("flex min-w-0 flex-col gap-4 rounded-lg bg-surface p-4 ring-edge md:p-5", className)}>
      <div className="flex min-h-7 flex-wrap items-center justify-between gap-x-4 gap-y-2">
        <h2 className="text-[13px] font-[590] text-strong">{title}</h2>
        {aside}
      </div>
      {children}
    </section>
  );
}
