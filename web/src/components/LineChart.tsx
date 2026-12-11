import { useEffect, useMemo, useRef, useState, type KeyboardEvent, type PointerEvent } from "react";
import type { Point } from "../types";

interface Props {
  title: string;
  points: Point[];
  since: Date;
  until: Date;
  format: (v: number) => string;
  height?: number;
  /** Fixed top of the y scale (e.g. 100 for percent); otherwise from data. */
  yMax?: number;
  /** "bytes" rounds the scale in binary units (16 GiB, not 14.9 GiB);
   *  "count" keeps every tick a whole number. */
  unit?: "bytes" | "count" | "number";
}

const PAD = { top: 12, right: 64, bottom: 22, left: 52 };

// niceMax rounds up to 1, 2, 2.5, or 5 times a power of ten.
export function niceMax(v: number): number {
  if (v <= 0) return 1;
  const p = 10 ** Math.floor(Math.log10(v));
  for (const m of [1, 2, 2.5, 5, 10]) if (v <= m * p) return m * p;
  return 10 * p;
}

// niceMaxBytes rounds up in binary units (KiB, MiB, GiB, ...).
export function niceMaxBytes(v: number): number {
  if (v <= 0) return 1024 ** 3;
  let scale = 1;
  while (v / scale >= 1024) scale *= 1024;
  return niceMax(v / scale) * scale;
}

// ticksFor returns baseline and top, plus the middle when its label is
// distinct; a repeated label would sit at the wrong height.
export function ticksFor(top: number, format: (v: number) => string): number[] {
  const mid = top / 2;
  const labels = new Set([format(0), format(top)]);
  return labels.has(format(mid)) ? [0, top] : [0, mid, top];
}

// niceMaxCount picks an even whole-number top so the middle tick is whole.
export function niceMaxCount(v: number): number {
  const top = Math.max(niceMax(v), 2);
  return Number.isInteger(top / 2) ? top : 2 * Math.ceil(top / 2);
}

// segments splits points where the gap is much larger than usual, so the
// line never draws across missing snapshots as if values were continuous.
export function segments(points: Point[]): Point[][] {
  if (points.length < 2) return points.length ? [points] : [];
  const ts = points.map((p) => Date.parse(p.t));
  const gaps = ts.slice(1).map((t, i) => t - ts[i]!).sort((a, b) => a - b);
  const median = gaps[Math.floor(gaps.length / 2)]!;
  const limit = Math.max(median * 3, 60_000);
  const out: Point[][] = [[points[0]!]];
  for (let i = 1; i < points.length; i++) {
    if (ts[i]! - ts[i - 1]! > limit) out.push([]);
    out[out.length - 1]!.push(points[i]!);
  }
  return out;
}

function useWidth(ref: React.RefObject<HTMLDivElement | null>, fallback: number): number {
  const [w, setW] = useState(fallback);
  useEffect(() => {
    const el = ref.current;
    if (!el || typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver(([e]) => e && setW(Math.max(e.contentRect.width, 240)));
    ro.observe(el);
    return () => ro.disconnect();
  }, [ref]);
  return w;
}

/** Single-series line chart: one hue, no legend (the title names it). */
export function LineChart({ title, points, since, until, format, height = 180, yMax, unit = "number" }: Props) {
  const box = useRef<HTMLDivElement>(null);
  const width = useWidth(box, 640);
  const [active, setActive] = useState<number | null>(null);
  const [showTable, setShowTable] = useState(false);

  const t0 = since.getTime();
  const t1 = until.getTime();
  const peak = Math.max(0, ...points.map((p) => p.v)) * 1.1;
  const top = yMax ?? (unit === "bytes" ? niceMaxBytes(peak) : unit === "count" ? niceMaxCount(peak) : niceMax(peak));
  const iw = width - PAD.left - PAD.right;
  const ih = height - PAD.top - PAD.bottom;
  const x = (t: number) => PAD.left + ((t - t0) / Math.max(t1 - t0, 1)) * iw;
  const y = (v: number) => PAD.top + ih - (Math.min(v, top) / top) * ih;

  const segs = useMemo(() => segments(points), [points]);
  const ticks = ticksFor(top, format);
  const last = points[points.length - 1];

  const nearest = (px: number) => {
    let best = 0;
    let bestD = Infinity;
    points.forEach((p, i) => {
      const d = Math.abs(x(Date.parse(p.t)) - px);
      if (d < bestD) {
        bestD = d;
        best = i;
      }
    });
    return best;
  };
  const onMove = (e: PointerEvent<SVGSVGElement>) => {
    if (!points.length) return;
    const r = e.currentTarget.getBoundingClientRect();
    setActive(nearest(((e.clientX - r.left) / r.width) * width));
  };
  const onKey = (e: KeyboardEvent<SVGSVGElement>) => {
    if (!points.length) return;
    if (e.key === "ArrowLeft") setActive((a) => Math.max((a ?? points.length) - 1, 0));
    else if (e.key === "ArrowRight") setActive((a) => Math.min((a ?? -1) + 1, points.length - 1));
    else if (e.key === "Escape") setActive(null);
    else return;
    e.preventDefault();
  };

  const ap = active !== null ? points[active] : undefined;
  const fmtTime = (iso: string) =>
    new Date(iso).toLocaleString([], { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" });

  return (
    <div className="card">
      <div className="chart-head">
        <h2>{title}</h2>
        {last && <span className="muted">now {format(last.v)}</span>}
        <button onClick={() => setShowTable((s) => !s)} aria-pressed={showTable}>
          {showTable ? "Show chart" : "Show table"}
        </button>
      </div>
      {points.length === 0 ? (
        <div className="empty">No measurements in this range. Snapshots are saved while Forge commands or dashboards run.</div>
      ) : showTable ? (
        <table>
          <thead>
            <tr>
              <th>Time</th>
              <th className="num">{title}</th>
            </tr>
          </thead>
          <tbody>
            {points
              .slice()
              .reverse()
              .map((p) => (
                <tr key={p.t}>
                  <td>{fmtTime(p.t)}</td>
                  <td className="num">{format(p.v)}</td>
                </tr>
              ))}
          </tbody>
        </table>
      ) : (
        <div className="chart" ref={box}>
          <svg
            viewBox={`0 0 ${width} ${height}`}
            height={height}
            role="img"
            aria-label={`${title}: ${points.length} measurements, latest ${last ? format(last.v) : "none"}. Use arrow keys to read values.`}
            tabIndex={0}
            onPointerMove={onMove}
            onPointerLeave={() => setActive(null)}
            onKeyDown={onKey}
            onBlur={() => setActive(null)}
          >
            {ticks.map((v, i) => (
              <g key={i}>
                <line className={i === 0 ? "baseline" : "gridline"} x1={PAD.left} x2={PAD.left + iw} y1={y(v)} y2={y(v)} />
                <text className="tick" x={PAD.left - 8} y={y(v) + 4} textAnchor="end">
                  {format(v)}
                </text>
              </g>
            ))}
            <text className="tick" x={PAD.left} y={height - 4}>
              {fmtTime(since.toISOString())}
            </text>
            <text className="tick" x={PAD.left + iw} y={height - 4} textAnchor="end">
              now
            </text>
            {segs.map((s, i) => {
              const d = s.map((p, j) => `${j ? "L" : "M"}${x(Date.parse(p.t)).toFixed(1)},${y(p.v).toFixed(1)}`).join("");
              const first = s[0]!;
              const lastP = s[s.length - 1]!;
              const area = `${d}L${x(Date.parse(lastP.t)).toFixed(1)},${y(0)}L${x(Date.parse(first.t)).toFixed(1)},${y(0)}Z`;
              return (
                <g key={i}>
                  {s.length > 1 && <path className="area" d={area} />}
                  {s.length > 1 ? <path className="line" d={d} /> : <circle className="dot" cx={x(Date.parse(first.t))} cy={y(first.v)} r={4} />}
                </g>
              );
            })}
            {last && (
              <>
                <circle className="dot" cx={x(Date.parse(last.t))} cy={y(last.v)} r={4} />
                <text className="endlabel" x={x(Date.parse(last.t)) + 8} y={y(last.v) + 4}>
                  {format(last.v)}
                </text>
              </>
            )}
            {ap && (
              <>
                <line className="crosshair" x1={x(Date.parse(ap.t))} x2={x(Date.parse(ap.t))} y1={PAD.top} y2={PAD.top + ih} />
                <circle className="dot" cx={x(Date.parse(ap.t))} cy={y(ap.v)} r={4} />
              </>
            )}
          </svg>
          {ap && (
            <div
              className="tooltip"
              role="status"
              style={{
                left: `${(x(Date.parse(ap.t)) / width) * 100}%`,
                top: 0,
                transform: x(Date.parse(ap.t)) > width * 0.7 ? "translateX(calc(-100% - 10px))" : "translateX(10px)",
              }}
            >
              <strong>{format(ap.v)}</strong>
              <span className="muted">{fmtTime(ap.t)}</span>
            </div>
          )}
        </div>
      )}
    </div>
  );
}
