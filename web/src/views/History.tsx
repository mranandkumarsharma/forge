import { useMemo, useState } from "react";
import { usePoll } from "../hooks";
import { bytes, compact, dateTime, duration, pct } from "../format";
import type { Comparison, History, Series } from "../types";
import { LineChart } from "../components/LineChart";
import { ErrorBanner } from "./common";

const RANGES = [
  { label: "1 hour", value: "1h", ms: 3_600_000 },
  { label: "24 hours", value: "24h", ms: 86_400_000 },
  { label: "7 days", value: "7d", ms: 7 * 86_400_000 },
  { label: "14 days", value: "14d", ms: 14 * 86_400_000 },
] as const;

type Range = (typeof RANGES)[number];

const REFRESH = 60_000;

export function HistoryView() {
  const [range, setRange] = useState<Range>(RANGES[1]);
  const hist = usePoll<History>(`history?since=${range.value}`, REFRESH);
  const until = useMemo(() => new Date(), [hist.data]); // eslint-disable-line react-hooks/exhaustive-deps
  const since = new Date(until.getTime() - range.ms);

  return (
    <div>
      {/* One filter row above everything it scopes. */}
      <div className="toolbar">
        <div className="presets" role="group" aria-label="Time range">
          {RANGES.map((r) => (
            <button key={r.value} aria-pressed={r.value === range.value} onClick={() => setRange(r)}>
              {r.label}
            </button>
          ))}
        </div>
        {hist.data && (
          <span className="muted">
            {hist.data.snapshots.length} snapshots · largest gap {duration(hist.data.largest_gap_ns)}. Lines break where snapshots are missing.
          </span>
        )}
      </div>
      <ErrorBanner error={hist.error} />
      <div className="grid two">
        <SeriesChart metric="cpu" title="CPU busy" range={range.value} since={since} until={until} format={(v) => pct(v, 0)} yMax={100} />
        <SeriesChart metric="memory_available" title="Memory available" range={range.value} since={since} until={until} format={bytes} unit="bytes" />
        <SeriesChart metric="disk_free" title="Data volume free" range={range.value} since={since} until={until} format={bytes} unit="bytes" />
        <SeriesChart metric="findings" title="Open problems (warnings and errors)" range={range.value} since={since} until={until} format={compact} unit="count" />
      </div>
      {hist.data && (
        <div className="grid two">
          <Changes title="Findings" c={hist.data.findings} />
          <Changes title="Containers" c={hist.data.containers} />
          <Changes title="Listening TCP ports" c={hist.data.ports} />
        </div>
      )}
    </div>
  );
}

function SeriesChart(props: { metric: string; title: string; range: string; since: Date; until: Date; format: (v: number) => string; yMax?: number; unit?: "bytes" | "count" | "number" }) {
  const { data, error, stale } = usePoll<Series>(`series?metric=${props.metric}&since=${props.range}`, REFRESH);
  return (
    <div className={stale && data ? "stale" : undefined}>
      {error ? (
        <div className="card">
          <h2>{props.title}</h2>
          <div className="empty">{error.message}</div>
        </div>
      ) : (
        <LineChart title={props.title} points={data?.points ?? []} since={props.since} until={props.until} format={props.format} yMax={props.yMax} unit={props.unit} />
      )}
    </div>
  );
}

function Changes({ title, c }: { title: string; c: Comparison }) {
  return (
    <div className="card">
      <h2>{title}</h2>
      {!c.from || !c.to ? (
        <div className="empty">Fewer than two snapshots with this data in the range.</div>
      ) : (
        <>
          <p className="muted" style={{ marginTop: 0 }}>
            {dateTime(c.from.taken_at)} → {dateTime(c.to.taken_at)}
          </p>
          {c.changes.length === 0 ? (
            <div className="empty">No changes.</div>
          ) : (
            <ul className="changes" style={{ listStyle: "none", padding: 0, margin: 0 }}>
              {c.changes.map((ch) => (
                <li key={ch.kind + ch.entity}>
                  <span className="kind" aria-label={ch.kind}>
                    {ch.kind === "added" ? "+" : ch.kind === "removed" ? "−" : "~"}
                  </span>
                  <span className="mono">{ch.entity}</span>{" "}
                  <span className="muted">
                    {ch.kind === "changed" ? `${ch.before} → ${ch.after}` : (ch.after ?? ch.before)}
                  </span>
                </li>
              ))}
            </ul>
          )}
        </>
      )}
    </div>
  );
}
