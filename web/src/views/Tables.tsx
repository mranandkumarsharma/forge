import { usePoll } from "../hooks";
import { bytes, home, pct } from "../format";
import type { Container, Docker, Listener, Ports, ProcessRow, Processes, Project, Projects } from "../types";
import { DataTable } from "../components/DataTable";
import { ErrorBanner, Limitations } from "./common";

export function ProcessesView({ interval }: { interval: number }) {
  const { data, error, stale } = usePoll<Processes>("processes", interval);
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
  const { data, error, stale } = usePoll<Ports>("ports?udp=1", interval);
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
            ]}
          />
        </div>
      )}
      <Limitations runs={data?.collectors} />
    </div>
  );
}

export function ContainersView({ interval }: { interval: number }) {
  const { data, error, stale } = usePoll<Docker>("docker", interval);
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
            ]}
            empty="No containers."
          />
        </div>
      )}
      <Limitations runs={data?.collectors} />
    </div>
  );
}

export function ProjectsView({ interval }: { interval: number }) {
  const { data, error, stale } = usePoll<Projects>("projects", interval);
  return (
    <div className={stale && data ? "stale" : undefined}>
      <ErrorBanner error={error} />
      {data && (
        <div className="card">
          <p className="muted" style={{ marginTop: 0 }}>
            Searched {data.roots.map(home).join(", ")}. Links by working directory are medium confidence.
          </p>
          <DataTable<Project>
            rows={data.projects}
            rowKey={(p) => p.root}
            filterText={(p) => `${p.root} ${p.markers.join(" ")} ${p.processes.map((x) => x.name).join(" ")}`}
            initialSort={{ key: "activity", desc: true }}
            columns={[
              { key: "root", title: "Project", render: (p) => home(p.root), sort: (p) => p.root, className: "mono" },
              {
                key: "activity",
                title: "Processes",
                render: (p) =>
                  p.processes.length ? (
                    <span title={p.processes.map((x) => `${x.name} (${x.pid}): ${x.confidence} – ${x.evidence}`).join("\n")}>
                      {[...new Set(p.processes.map((x) => x.name))].slice(0, 3).join(", ")}
                      {p.processes.length > 3 && <span className="muted"> ({p.processes.length})</span>}
                    </span>
                  ) : (
                    "–"
                  ),
                sort: (p) => p.processes.length + p.ports.length + p.containers.length,
              },
              { key: "ports", title: "Ports", render: (p) => p.ports.join(" ") || "–", className: "mono" },
              { key: "containers", title: "Containers", render: (p) => p.containers.join(", ") || "–" },
              { key: "markers", title: "Markers", render: (p) => p.markers.map((m) => <span key={m} className="pill">{m}</span>) },
            ]}
            empty="No projects found under the configured roots."
          />
        </div>
      )}
      <Limitations runs={data?.collectors} />
    </div>
  );
}
