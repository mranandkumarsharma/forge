import { usePoll } from "../hooks";
import { dateTime, home } from "../format";
import type { Health, StoredFinding } from "../types";
import { SeverityBadge } from "../components/Severity";
import { ErrorBanner, Limitations } from "./common";

export function FindingsView({ interval, selected, onSelect }: { interval: number; selected: string | null; onSelect: (id: string | null) => void }) {
  const { data, error, stale } = usePoll<Health>("health", interval);
  const findings = data?.findings ?? [];
  return (
    <div className={stale && data ? "stale" : undefined}>
      <ErrorBanner error={error} />
      {data && (
        <div className="grid two" style={{ alignItems: "start" }}>
          <div className="card">
            <h2>Current findings ({findings.length})</h2>
            {findings.length === 0 ? (
              <div className="empty">
                No problems found.
                {data.expectations_configured === 0 && " Add expectations to the config file so Forge can check that your services are running."}
              </div>
            ) : (
              <table>
                <tbody>
                  {findings.map((f) => (
                    <tr key={f.id} className="clickable" aria-selected={selected === f.id} onClick={() => onSelect(f.id)} style={selected === f.id ? { background: "var(--hover)" } : undefined}>
                      <td style={{ width: 110 }}>
                        <SeverityBadge severity={f.severity} />
                      </td>
                      <td>
                        {f.title}
                        <div className="muted mono">{f.id}</div>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            )}
          </div>
          {selected && <FindingDetail id={selected} onClose={() => onSelect(null)} />}
        </div>
      )}
      <Limitations runs={data?.collectors} />
    </div>
  );
}

// FindingDetail shows the stored evidence: the same document as `forge explain`.
export function FindingDetail({ id, onClose }: { id: string; onClose: () => void }) {
  const { data, error } = usePoll<StoredFinding>(`findings/${encodeURIComponent(id)}`, 0);
  return (
    <div className="card detail">
      <div className="chart-head">
        <h2>Evidence</h2>
        <button onClick={onClose}>Close</button>
      </div>
      {error && (
        <div className="empty">
          {error.message.includes("not found")
            ? "Not saved yet: findings are stored with the next saved snapshot (at most every 5 minutes), or run 'forge health'."
            : error.message}
        </div>
      )}
      {data && (
        <>
          <p style={{ marginTop: 0 }}>
            <SeverityBadge severity={data.severity} /> <strong>{data.title}</strong>
          </p>
          <p>{data.explanation}</p>
          <dl>
            <dt>Finding</dt>
            <dd className="mono">{data.id}</dd>
            <dt>Confidence</dt>
            <dd>{data.confidence}</dd>
            <dt>Subject</dt>
            <dd>{data.subject.label}</dd>
            <dt>Observed</dt>
            <dd>
              {dateTime(data.taken_at)}
              {data.occurrences > 1 && <span className="muted"> · seen in {data.occurrences} snapshots since {dateTime(data.first_seen)}</span>}
            </dd>
          </dl>
          <table>
            <thead>
              <tr>
                <th>Evidence</th>
                <th>Value</th>
                <th>Source</th>
              </tr>
            </thead>
            <tbody>
              {data.evidence.map((e, i) => (
                <tr key={i}>
                  <td>{e.label}</td>
                  <td style={{ overflowWrap: "anywhere" }}>{home(e.value)}</td>
                  <td className="muted">{e.source}</td>
                </tr>
              ))}
            </tbody>
          </table>
          <h2 style={{ marginTop: 16 }}>Next step</h2>
          <div className="next">{data.next_step}</div>
        </>
      )}
    </div>
  );
}
