"use client";

import * as React from "react";

// A single-series column chart (one measure over time), built from plain HTML so it resizes
// with its container. Following the dataviz rules: one hue (the brand orange, validated
// against both surfaces), columns at most 24px wide with a 4px rounded top and a square
// baseline, hairline gridlines, clean y ticks, a hover/focus tooltip on every column (the hit
// target is the whole slot), sparse x labels, and a table view for every value. No legend: one
// series, named by the chart title.

export type Point = { key: string; label: string; value: number; detail?: string };

function niceStep(max: number, ticks = 4): number {
  if (max <= 0) return 1;
  const raw = max / ticks;
  const mag = 10 ** Math.floor(Math.log10(raw));
  const n = raw / mag;
  return (n <= 1 ? 1 : n <= 2 ? 2 : n <= 5 ? 5 : 10) * mag;
}

const fmt = new Intl.NumberFormat("en-IN");

export function ColumnChart({
  title,
  unit,
  points,
  height = 180,
  empty,
}: {
  title: string;
  unit: string;
  points: Point[];
  height?: number;
  empty: string;
}) {
  const [hover, setHover] = React.useState<number | null>(null);
  const id = React.useId();
  if (points.length === 0) {
    return (
      <figure className="rounded-lg border border-border p-4">
        <figcaption className="text-sm font-medium">{title}</figcaption>
        <p className="mt-6 mb-4 text-sm text-muted-foreground">{empty}</p>
      </figure>
    );
  }
  const max = Math.max(...points.map((p) => p.value));
  const step = niceStep(max);
  const top = Math.max(step, Math.ceil(max / step) * step);
  const ticks = Array.from({ length: Math.round(top / step) + 1 }, (_, i) => i * step);
  // Label at most ~6 x positions, always including the first and last.
  const every = Math.max(1, Math.ceil(points.length / 6));
  const showX = (i: number) => i === 0 || i === points.length - 1 || (i % every === 0 && points.length - 1 - i >= every / 2);
  const active = hover === null ? null : points[hover];
  return (
    <figure className="rounded-lg border border-border p-4" aria-labelledby={`${id}-t`}>
      <figcaption id={`${id}-t`} className="text-sm font-medium">
        {title}
      </figcaption>
      <div className="mt-4 flex gap-2">
        {/* y axis */}
        <div className="relative w-10 shrink-0 text-right text-xs text-muted-foreground" style={{ height }} aria-hidden>
          {ticks.map((t) => (
            <span key={t} className="absolute right-0 -translate-y-1/2 tabular-nums" style={{ bottom: `${(t / top) * 100}%` }}>
              {fmt.format(t)}
            </span>
          ))}
        </div>
        <div className="relative min-w-0 flex-1">
          <div className="relative" style={{ height }}>
            {ticks.map((t) => (
              <div key={t} className="absolute inset-x-0 border-t border-border" style={{ bottom: `${(t / top) * 100}%` }} aria-hidden />
            ))}
            <div className="absolute inset-0 flex items-end gap-0.5" role="list" aria-label={title}>
              {points.map((p, i) => (
                <button
                  key={p.key}
                  type="button"
                  role="listitem"
                  aria-label={`${p.label}: ${fmt.format(p.value)} ${unit}${p.detail ? `, ${p.detail}` : ""}`}
                  className="group flex h-full min-w-0 flex-1 items-end justify-center outline-none focus-visible:bg-muted/60"
                  onMouseEnter={() => setHover(i)}
                  onMouseLeave={() => setHover(null)}
                  onFocus={() => setHover(i)}
                  onBlur={() => setHover(null)}
                >
                  <span
                    className="block w-full max-w-6 rounded-t-[4px] bg-kumo-brand transition-opacity group-hover:opacity-80"
                    style={{ height: `${(p.value / top) * 100}%`, minHeight: p.value > 0 ? 2 : 0 }}
                  />
                </button>
              ))}
            </div>
            {active ? (
              <div
                role="status"
                className="pointer-events-none absolute -top-2 z-10 -translate-x-1/2 -translate-y-full rounded-md border border-border bg-popover px-2.5 py-1.5 text-xs whitespace-nowrap text-popover-foreground shadow-sm"
                style={{ left: `${((hover! + 0.5) / points.length) * 100}%` }}
              >
                <p className="text-muted-foreground">{active.label}</p>
                <p className="font-medium tabular-nums">
                  {fmt.format(active.value)} {unit}
                </p>
                {active.detail ? <p className="tabular-nums text-muted-foreground">{active.detail}</p> : null}
              </div>
            ) : null}
          </div>
          <div className="mt-1.5 flex gap-0.5 text-xs text-muted-foreground" aria-hidden>
            {points.map((p, i) => (
              <span key={p.key} className="min-w-0 flex-1 overflow-visible text-center whitespace-nowrap">
                {showX(i) ? p.label : ""}
              </span>
            ))}
          </div>
        </div>
      </div>
      <details className="mt-3 text-sm">
        <summary className="cursor-pointer text-muted-foreground hover:text-foreground">Show as table</summary>
        <table className="mt-2 w-full text-left">
          <thead className="text-xs text-muted-foreground">
            <tr>
              <th className="py-1 font-normal">When</th>
              <th className="py-1 text-right font-normal">{unit[0].toUpperCase() + unit.slice(1)}</th>
              {points.some((p) => p.detail) ? <th className="py-1 text-right font-normal">Detail</th> : null}
            </tr>
          </thead>
          <tbody className="divide-y divide-border tabular-nums">
            {points.map((p) => (
              <tr key={p.key}>
                <td className="py-1">{p.label}</td>
                <td className="py-1 text-right">{fmt.format(p.value)}</td>
                {points.some((q) => q.detail) ? <td className="py-1 text-right">{p.detail ?? ""}</td> : null}
              </tr>
            ))}
          </tbody>
        </table>
      </details>
    </figure>
  );
}
