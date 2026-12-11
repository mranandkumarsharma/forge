import { useMemo, useState } from "react";
import { postDoc } from "../api";
import { usePoll } from "../hooks";
import { bytes, home, pct } from "../format";
import type { Container, Expectation, Home, ProjectCard, Suggestion } from "../types";
import { useActions } from "../components/Actions";
import { SeverityBadge } from "../components/Severity";
import { LogsDialog } from "../components/LogsDialog";
import { UsageDialog } from "../components/UsageDialog";
import { ErrorBanner, Limitations } from "./common";

export function HomeView({ interval, onOpenFinding }: { interval: number; onOpenFinding: (id: string) => void }) {
  const { version } = useActions();
  const [bump, setBump] = useState(0);
  const { data, error, stale } = usePoll<Home>("home", interval, version + bump);
  const [query, setQuery] = useState("");
  const [showIdle, setShowIdle] = useState(false);
  const [note, setNote] = useState<string | null>(null);

  const cards = useMemo(() => {
    const q = query.trim().toLowerCase();
    return (data?.projects ?? []).filter((p) => {
      if (q) return p.root.toLowerCase().includes(q) || p.processes.some((x) => x.name.toLowerCase().includes(q)) || p.ports.some((x) => String(x).includes(q));
      // By default: what is open, broken, or watched. Idle projects (and
      // their suggestions) appear with "Show idle projects".
      return showIdle || p.active || p.findings.length > 0 || p.watching.length > 0;
    });
  }, [data, query, showIdle]);

  const total = data?.projects.length ?? 0;
  const active = data?.projects.filter((p) => p.active).length ?? 0;

  return (
    <div className={stale && data ? "stale" : undefined}>
      <ErrorBanner error={error} />
      {note && (
        <div className="banner note" role="status">
          {note}{" "}
          <button className="btn small" onClick={() => setNote(null)}>
            Dismiss
          </button>
        </div>
      )}
      <div className="toolbar">
        <input type="search" placeholder="Find a project, process, or port…" aria-label="Find a project" value={query} onChange={(e) => setQuery(e.target.value)} />
        <label>
          <input type="checkbox" checked={showIdle} onChange={(e) => setShowIdle(e.target.checked)} /> Show idle projects
        </label>
        <span className="muted">
          {active} open · {total} projects
        </span>
      </div>
      {data && data.other_findings.length > 0 && (
        <div className="card">
          <h2>Other problems</h2>
          {data.other_findings.map((f) => (
            <div key={f.id} className="row clickable" onClick={() => onOpenFinding(f.id)}>
              <SeverityBadge severity={f.severity} /> <span className="grow">{f.title}</span>
            </div>
          ))}
        </div>
      )}
      {data && cards.length === 0 && (
        <div className="empty">
          {total === 0
            ? "No projects found. Add your code folders to projects.roots in ~/.config/forge/config.yaml."
            : query
              ? "No project matches."
              : "Nothing is running in your projects right now. Tick 'Show idle projects' to see all of them."}
        </div>
      )}
      <div className="projects">
        {cards.map((p) => (
          <Project key={p.root} p={p} onOpenFinding={onOpenFinding} onChanged={() => setBump((b) => b + 1)} onNote={setNote} />
        ))}
      </div>
      <Limitations runs={data?.collectors} />
    </div>
  );
}

function Project({ p, onOpenFinding, onChanged, onNote }: { p: ProjectCard; onOpenFinding: (id: string) => void; onChanged: () => void; onNote: (s: string) => void }) {
  const { act } = useActions();
  const [logs, setLogs] = useState<{ title: string; query: string } | null>(null);
  const [usage, setUsage] = useState(false);
  // Servers (processes with listening ports) are what a project "runs";
  // everything else in the folder (shells, editors, tools) is folded away.
  const servers = p.processes.filter((x) => x.ports.length > 0);
  const others = p.processes.filter((x) => x.ports.length === 0);
  const runningContainers = p.container_details.filter((c) => c.state === "running").length;
  const summary =
    servers.length > 0 || runningContainers > 0
      ? [servers.length > 0 && `${servers.length} server${servers.length > 1 ? "s" : ""}`, runningContainers > 0 && `${runningContainers} container${runningContainers > 1 ? "s" : ""}`]
          .filter(Boolean)
          .join(" · ")
      : p.active
        ? "open (no servers)"
        : "idle";

  const open = (target: "editor" | "finder" | "terminal") =>
    postDoc<{ app: string }>("open", { target, project: p.root })
      .then((r) => onNote(`Opened ${p.name} in ${r.app}.`))
      .catch((e: Error) => onNote(e.message));
  const watch = (s: Suggestion) =>
    postDoc("watch", { name: s.name, port: s.port, owner: s.owner, project: p.root })
      .then(() => {
        onNote(`Watching ${s.name} on port ${s.port}. Forge will flag it when it stops or something else takes the port.`);
        onChanged();
      })
      .catch((e: Error) => onNote(e.message));
  const unwatch = (name: string) =>
    postDoc("watch", { name, remove: true })
      .then(() => onChanged())
      .catch((e: Error) => onNote(e.message));

  return (
    <article className={`project${p.findings.some((f) => f.severity !== "info") ? " has-problems" : ""}`} aria-label={`Project ${p.name}`}>
      <div className="project-head">
        <span className={`status-dot${servers.length > 0 || runningContainers > 0 ? " on" : ""}`} aria-hidden="true" />
        <h3>{p.name}</h3>
        <span className="muted">{summary}</span>
        {p.branch && (
          <span className="chip" title={p.detached ? "detached HEAD" : "git branch"}>
            ⎇ {p.branch}
            {p.changes !== null && p.changes > 0 && <strong> · {p.changes} changed</strong>}
          </span>
        )}
      </div>
      <div className="path">{home(p.root)}</div>
      {p.processes.length > 0 && (
        <div className="row muted">
          <span>
            CPU {pct(p.cpu_percent, 0)} · memory {bytes(p.rss_bytes)} · {p.processes.length} process{p.processes.length === 1 ? "" : "es"}
          </span>
          <button className="btn small" onClick={() => setUsage(true)}>
            Usage history
          </button>
        </div>
      )}
      <div className="btn-row">
        <button className="btn small" onClick={() => open("editor")}>
          Open in editor
        </button>
        <button className="btn small" onClick={() => open("finder")}>
          Finder
        </button>
        <button className="btn small" onClick={() => open("terminal")}>
          Terminal
        </button>
        {(servers.length > 0 || runningContainers > 0) && (
          <button className="btn small" onClick={() => act({ kind: "project.stop", project: p.root })}>
            Stop project…
          </button>
        )}
      </div>

      {p.findings.length > 0 && (
        <section>
          <h4>Problems</h4>
          {p.findings.map((f) => (
            <div key={f.id} className="row clickable" onClick={() => onOpenFinding(f.id)}>
              <SeverityBadge severity={f.severity} /> <span className="grow">{f.title}</span>
            </div>
          ))}
        </section>
      )}

      {servers.length > 0 && (
        <section>
          <h4>Servers</h4>
          {servers.map((x) => (
            <div key={`${x.pid}@${x.start_time_ms}`} className="row">
              <span className="grow" title={`${x.confidence} confidence: ${x.evidence}`}>
                {x.name} <span className="muted">PID {x.pid}</span>
              </span>
              {x.ports.map((port) => (
                <a key={port} className="portlink" href={`http://localhost:${port}`} target="_blank" rel="noreferrer noopener" title="Open in browser">
                  :{port}
                </a>
              ))}
              {x.own && (
                <button className="btn small" onClick={() => act({ kind: "process.stop", pid: x.pid, start_time_ms: x.start_time_ms })}>
                  Stop…
                </button>
              )}
            </div>
          ))}
        </section>
      )}

      {p.runnables.length > 0 && (
        <section>
          <h4>Start</h4>
          {p.runnables.map((r) => (
            <div key={r.id} className="row">
              <span className="grow mono" title={`from ${r.source}`}>
                {r.display}
              </span>
              {r.running_pid ? (
                <span className="chip">running · PID {r.running_pid}</span>
              ) : (
                <button className="btn small primary" onClick={() => act({ kind: "project.start", project: p.root, runnable: r.id })}>
                  Start…
                </button>
              )}
              {r.has_log && (
                <button className="btn small" onClick={() => setLogs({ title: `${p.name}: ${r.display}`, query: `runnable=${r.id}` })}>
                  Logs
                </button>
              )}
            </div>
          ))}
        </section>
      )}

      {p.container_details.length > 0 && (
        <section>
          <h4>Containers</h4>
          {p.container_details.map((c) => (
            <ContainerRow key={c.id} c={c} onLogs={() => setLogs({ title: c.name, query: `container=${encodeURIComponent(c.id)}` })} />
          ))}
        </section>
      )}

      {p.watching.length > 0 && (
        <section>
          <h4>Watching</h4>
          {p.watching.map((e) => (
            <WatchedRow key={e.name} e={e} onUnwatch={() => unwatch(e.name)} onChanged={onChanged} onNote={onNote} />
          ))}
        </section>
      )}

      {p.suggestions.length > 0 && (
        <section>
          <h4>Forge suggests watching</h4>
          {p.suggestions.map((s) => (
            <div key={s.port} className="row suggestion">
              <span className="grow">
                <strong>{s.name}</strong> on :{s.port} <span className="muted">— from {s.source}</span>
              </span>
              <button className="btn small primary" onClick={() => watch(s)}>
                Watch
              </button>
            </div>
          ))}
        </section>
      )}

      {others.length > 0 && (
        <section>
          <details>
            <summary className="muted">Other processes in this folder ({others.length}) — shells, editors, tools</summary>
            {others.map((x) => (
              <div key={`${x.pid}@${x.start_time_ms}`} className="row">
                <span className="grow" title={`${x.confidence} confidence: ${x.evidence}`}>
                  {x.name} <span className="muted">PID {x.pid} · {x.confidence}</span>
                </span>
                {x.own && (
                  <button className="btn small" onClick={() => act({ kind: "process.stop", pid: x.pid, start_time_ms: x.start_time_ms })}>
                    Stop…
                  </button>
                )}
              </div>
            ))}
          </details>
        </section>
      )}
      {logs && <LogsDialog title={logs.title} query={logs.query} onClose={() => setLogs(null)} />}
      {usage && <UsageDialog name={p.name} root={p.root} onClose={() => setUsage(false)} />}
    </article>
  );
}

// WatchedRow shows a watched service and lets the user set a health URL,
// which Forge then requests every check.
function WatchedRow({ e, onUnwatch, onChanged, onNote }: { e: Expectation; onUnwatch: () => void; onChanged: () => void; onNote: (s: string) => void }) {
  const [editing, setEditing] = useState(false);
  const [url, setUrl] = useState(e.url ?? `http://localhost:${e.port}/`);
  const save = (value: string) =>
    postDoc("watch", { name: e.name, url: value, set_url: true })
      .then(() => {
        setEditing(false);
        onNote(value ? `Forge now checks ${value} for ${e.name}.` : `Health check removed for ${e.name}.`);
        onChanged();
      })
      .catch((err: Error) => onNote(err.message));
  return (
    <div className="row">
      <span className="grow">
        {e.name} :{e.port}
        {e.url && !editing && <span className="muted mono"> · checks {e.url}</span>}
      </span>
      {editing ? (
        <>
          <input aria-label={`Health URL for ${e.name}`} value={url} onChange={(ev) => setUrl(ev.target.value)} style={{ minWidth: 220 }} />
          <button className="btn small primary" onClick={() => save(url.trim())}>
            Save
          </button>
          <button className="btn small" onClick={() => setEditing(false)}>
            Cancel
          </button>
        </>
      ) : (
        <button className="btn small" onClick={() => setEditing(true)}>
          {e.url ? "Edit health URL" : "Health URL…"}
        </button>
      )}
      {e.url && !editing && (
        <button className="btn small" onClick={() => save("")}>
          Remove check
        </button>
      )}
      <button className="btn small" aria-label={`Stop watching ${e.name}`} onClick={onUnwatch}>
        ✕
      </button>
    </div>
  );
}

export function ContainerRow({ c, onLogs }: { c: Container; onLogs?: () => void }) {
  const { act } = useActions();
  const running = c.state === "running";
  return (
    <div className="row">
      <span className="grow">
        {c.name} <span className="muted">{c.health ? `${c.state}, ${c.health}` : c.state}</span>
      </span>
      {onLogs && (
        <button className="btn small" onClick={onLogs}>
          Logs
        </button>
      )}
      {running ? (
        <>
          <button className="btn small" onClick={() => act({ kind: "container.restart", container_id: c.id })}>
            Restart…
          </button>
          <button className="btn small" onClick={() => act({ kind: "container.stop", container_id: c.id })}>
            Stop…
          </button>
        </>
      ) : (
        <button className="btn small" onClick={() => act({ kind: "container.start", container_id: c.id })}>
          Start…
        </button>
      )}
    </div>
  );
}
