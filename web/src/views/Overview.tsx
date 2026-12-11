import { usePoll } from "../hooks";
import { bytes, pct } from "../format";
import type { Health, Inspect } from "../types";
import { Meter, StatTile } from "../components/Tiles";
import { SeverityBadge } from "../components/Severity";
import { ErrorBanner, Limitations } from "./common";

export function Overview({ interval, onOpenFinding }: { interval: number; onOpenFinding: (id: string) => void }) {
  const ins = usePoll<Inspect>("inspect?top=8", interval);
  const health = usePoll<Health>("health", interval);
  const d = ins.data;
  const h = d?.host;
  const data = d?.filesystems.find((f) => !f.read_only);
  const memUsed = h && h.mem_available_bytes !== null ? h.mem_total_bytes - h.mem_available_bytes : null;
  const problems = health.data?.findings.filter((f) => f.severity !== "info").length ?? 0;

  return (
    <div className={ins.stale && d ? "stale" : undefined}>
      <ErrorBanner error={ins.error ?? health.error} />
      {!d && !ins.error && <div className="empty">Collecting… the first sample takes about a second.</div>}
      {d && (
        <>
          <div className="grid tiles">
            <StatTile label="CPU busy" value={pct(h?.cpu_percent ?? null)} sub={h ? `${h.cpu_count} cores · sum of process CPU` : undefined}>
              <Meter label="CPU busy" fraction={h?.cpu_percent != null ? h.cpu_percent / 100 : null} />
            </StatTile>
            <StatTile label="Memory used" value={bytes(memUsed)} sub={h ? `of ${bytes(h.mem_total_bytes)}${h.mem_pressure && h.mem_pressure >= 2 ? " · kernel reports pressure" : ""}` : undefined}>
              <Meter label="Memory used" fraction={memUsed !== null && h ? memUsed / h.mem_total_bytes : null} />
            </StatTile>
            <StatTile label="Disk free" value={bytes(data?.available_bytes)} sub={data ? `of ${bytes(data.total_bytes)} on ${data.mount_point}` : undefined}>
              <Meter label="Disk used" fraction={data ? data.used_bytes / data.total_bytes : null} />
            </StatTile>
            <StatTile
              label="Problems"
              value={health.data ? problems : "…"}
              sub={health.data && health.data.expectations_configured === 0 ? "no expectations configured" : `${d.process_count} processes · ${d.tcp_listeners.length} ports`}
            />
          </div>

          <div className="card">
            <h2>Findings</h2>
            {health.data && health.data.findings.length === 0 && (
              <div className="empty">
                No problems found.
                {health.data.expectations_configured === 0 && " Add expectations to the config file so Forge can check that your services are running."}
              </div>
            )}
            {health.data && health.data.findings.length > 0 && (
              <table>
                <tbody>
                  {health.data.findings.map((f) => (
                    <tr key={f.id} className="clickable" onClick={() => onOpenFinding(f.id)}>
                      <td style={{ width: 110 }}>
                        <SeverityBadge severity={f.severity} />
                      </td>
                      <td>{f.title}</td>
                      <td className="muted">{f.confidence} confidence</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            )}
          </div>

          <div className="grid two">
            <div className="card">
              <h2>Top CPU</h2>
              <ProcTable rows={d.top_cpu} />
            </div>
            <div className="card">
              <h2>Top memory</h2>
              <ProcTable rows={d.top_memory} />
            </div>
          </div>

          {d.running_containers !== null && (
            <div className="card">
              <h2>Running containers ({d.running_containers.length})</h2>
              {d.running_containers.length === 0 ? (
                <div className="empty">None.</div>
              ) : (
                <table>
                  <thead>
                    <tr>
                      <th>Name</th>
                      <th>Health</th>
                      <th>Ports</th>
                      <th>Image</th>
                    </tr>
                  </thead>
                  <tbody>
                    {d.running_containers.map((c) => (
                      <tr key={c.id}>
                        <td>{c.name}</td>
                        <td>{c.health ?? "–"}</td>
                        <td className="mono">{[...new Set(c.ports.map((p) => `${p.host_port}→${p.container_port}`))].join(", ") || "–"}</td>
                        <td className="muted">{c.image}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              )}
            </div>
          )}
          <Limitations runs={d.collectors} />
        </>
      )}
    </div>
  );
}

function ProcTable({ rows }: { rows: Inspect["top_cpu"] }) {
  return (
    <table>
      <thead>
        <tr>
          <th>Process</th>
          <th className="num">CPU</th>
          <th className="num">Memory</th>
          <th>User</th>
        </tr>
      </thead>
      <tbody>
        {rows.map((p) => (
          <tr key={`${p.pid}@${p.start_time}`}>
            <td>
              {p.name} <span className="muted">{p.pid}</span>
            </td>
            <td className="num">{pct(p.cpu_percent)}</td>
            <td className="num">{bytes(p.rss_bytes)}</td>
            <td className="muted">{p.user}</td>
          </tr>
        ))}
      </tbody>
    </table>
  );
}
