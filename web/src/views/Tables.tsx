import { usePoll } from "../hooks";
import { bytes, home, pct } from "../format";
import type { Container, Docker, Listener, Ports, ProcessRow, Processes } from "../types";
import { DataTable } from "../components/DataTable";
import { useActions } from "../components/Actions";
import { LogsDialog } from "../components/LogsDialog";
import { useState } from "react";
import { ErrorBanner, Limitations } from "./common";

export function ProcessesView({ interval }: { interval: number }) {
  const { act, version } = useActions();
  const { data, error, stale } = usePoll<Processes>("processes", interval, version);
  return (
    <div className={stale && data ? "stale" : undefined}>
      <ErrorBanner error={error} />
      {data && (
        <div className="card">
          <DataTable<ProcessRow>
            rows={data.processes}
            rowKey={(p) => `${p.pid}@${p.start_time}`}
            filterText={(p) => `${p.name} ${p.pid} ${p.user} ${p.cwd ?? ""} ${p.project ?? ""}`}
            initialSort={{ key: "cpu", desc: true }}
            columns={[
              { key: "pid", title: "PID", render: (p) => p.pid, sort: (p) => p.pid, numeric: true },
              { key: "name", title: "Name", render: (p) => p.name, sort: (p) => p.name.toLowerCase() },
              { key: "cpu", title: "CPU", render: (p) => pct(p.cpu_percent), sort: (p) => p.cpu_percent ?? -1, numeric: true },
              { key: "mem", title: "Memory", render: (p) => bytes(p.rss_bytes), sort: (p) => p.rss_bytes ?? -1, numeric: true },
              { key: "user", title: "User", render: (p) => p.user, sort: (p) => p.user },
              {
                key: "project",
                title: "Project",
                render: (p) => (p.project ? <span title={`${p.project_confidence} confidence`}>{home(p.project)}</span> : "–"),
                sort: (p) => p.project ?? "",
              },
              { key: "cwd", title: "Working directory", render: (p) => home(p.cwd), className: "path mono" },
              {
                key: "act",
                title: "",
                render: (p) =>
                  p.own ? (
                    <span className="btn-row">
                      <button className="btn small" onClick={() => act({ kind: "process.stop", pid: p.pid, start_time_ms: p.start_time_ms })}>
                        Stop…
                      </button>
                      <button className="btn small" title="Force stop (SIGKILL)" onClick={() => act({ kind: "process.kill", pid: p.pid, start_time_ms: p.start_time_ms })}>
                        Force…
                      </button>
                    </span>
                  ) : null,
              },
            ]}
          />
          <p className="muted">? = not visible to Forge without root (processes owned by other users).</p>
        </div>
      )}
      <Limitations runs={data?.collectors} />
    </div>
  );
}

export function PortsView({ interval }: { interval: number }) {
  const { act, version } = useActions();
  const { data, error, stale } = usePoll<Ports>("ports?udp=1", interval, version);
  return (
    <div className={stale && data ? "stale" : undefined}>
      <ErrorBanner error={error} />
      {data && (
        <div className="card">
          <DataTable<Listener>
            rows={data.listeners}
            rowKey={(l) => `${l.protocol}:${l.address}:${l.port}:${l.pid ?? "?"}`}
            filterText={(l) => `${l.port} ${l.process_name ?? ""} ${l.container ?? ""} ${l.protocol}`}
            initialSort={{ key: "port", desc: false }}
            columns={[
              { key: "proto", title: "Proto", render: (l) => l.protocol, sort: (l) => l.protocol },
              { key: "port", title: "Port", render: (l) => l.port, sort: (l) => l.port, numeric: true },
              { key: "addr", title: "Address", render: (l) => l.address, className: "mono" },
              {
                key: "owner",
                title: "Owner",
                render: (l) =>
                  l.pid === null ? (
                    <span className="muted">unknown (permission)</span>
                  ) : (
                    <>
                      {l.process_name ?? "?"} <span className="muted">{l.pid}</span>
                      {l.container && <> → container {l.container}</>}
                    </>
                  ),
                sort: (l) => l.process_name ?? "",
              },
              { key: "user", title: "User", render: (l) => l.user ?? "?", sort: (l) => l.user ?? "" },
              {
                key: "open",
                title: "",
                render: (l) =>
                  l.protocol === "tcp" ? (
                    <span className="btn-row">
                      <a className="btn small" href={`http://localhost:${l.port}`} target="_blank" rel="noreferrer noopener">
                        Open
                      </a>
                      {(l.user === "you" || l.container) && (
                        <button className="btn small" onClick={() => act({ kind: "port.free", port: l.port })}>
                          Free…
                        </button>
                      )}
                    </span>
                  ) : null,
              },
            ]}
          />
        </div>
      )}
      <Limitations runs={data?.collectors} />
    </div>
  );
}

export function ContainersView({ interval }: { interval: number }) {
  const { act, version } = useActions();
  const [logs, setLogs] = useState<Container | null>(null);
  const { data, error, stale } = usePoll<Docker>("docker", interval, version);
  const d = data?.docker;
  return (
    <div className={stale && data ? "stale" : undefined}>
      <ErrorBanner error={error} />
      {data && !d && <div className="banner note">Docker is not available.</div>}
      {d && (
        <div className="card">
          <p className="muted" style={{ marginTop: 0 }}>
            {d.engine.kind} {d.engine.version} · context {d.engine.context} · {d.images?.length ?? 0} images · {d.volumes?.length ?? 0} volumes
          </p>
          <DataTable<Container>
            rows={d.containers}
            rowKey={(c) => c.id}
            filterText={(c) => `${c.name} ${c.image} ${c.state} ${c.compose_project ?? ""}`}
            initialSort={{ key: "state", desc: true }}
            columns={[
              { key: "name", title: "Name", render: (c) => c.name, sort: (c) => c.name },
              { key: "state", title: "State", render: (c) => c.state, sort: (c) => c.state },
              { key: "health", title: "Health", render: (c) => c.health ?? "–", sort: (c) => c.health ?? "" },
              { key: "status", title: "Status", render: (c) => <span className="muted">{c.status}</span> },
              { key: "ports", title: "Ports", render: (c) => [...new Set(c.ports.map((p) => `${p.host_port}→${p.container_port}`))].join(", ") || "–", className: "mono" },
              { key: "image", title: "Image", render: (c) => c.image, sort: (c) => c.image },
              { key: "compose", title: "Compose", render: (c) => (c.compose_project ? `${c.compose_project}/${c.compose_service ?? ""}` : "–") },
              {
                key: "act",
                title: "",
                render: (c) =>
                  c.state === "running" ? (
                    <span className="btn-row">
                      <button className="btn small" onClick={() => setLogs(c)}>
                        Logs
                      </button>
                      <button className="btn small" onClick={() => act({ kind: "container.restart", container_id: c.id })}>
                        Restart…
                      </button>
                      <button className="btn small" onClick={() => act({ kind: "container.stop", container_id: c.id })}>
                        Stop…
                      </button>
                    </span>
                  ) : (
                    <span className="btn-row">
                      <button className="btn small" onClick={() => setLogs(c)}>
                        Logs
                      </button>
                      <button className="btn small" onClick={() => act({ kind: "container.start", container_id: c.id })}>
                        Start…
                      </button>
                    </span>
                  ),
              },
            ]}
            empty="No containers."
          />
        </div>
      )}
      {logs && <LogsDialog title={logs.name} query={`container=${encodeURIComponent(logs.id)}`} onClose={() => setLogs(null)} />}
      <Limitations runs={data?.collectors} />
    </div>
  );
}
