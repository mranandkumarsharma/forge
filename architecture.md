# Forge — Architecture

**Status:** Initial Technical Design  
**Version:** 0.1  
**Platform:** macOS-first, local-only  
**Primary Language:** Go  
**Supporting Language:** Python (only where useful)

## 1. Overview

Forge is a local developer environment observability and intelligence tool.

It discovers processes, ports, Docker containers, projects, filesystem usage, and system resources. It correlates this information to help developers understand what is running, what is consuming resources, and why their local environment might be unhealthy.

Forge is designed as a read-only observability tool initially. It must never modify the user's machine without explicit approval.

## 2. Architectural Principles

1. Local-first: Core functionality works without cloud infrastructure.
2. Read-only by default: Discovery and diagnostics never modify the system.
3. Evidence-based: Every finding must be backed by collected data.
4. Lightweight: Forge must not become a significant source of CPU, memory, or disk usage.
5. Fault-tolerant: Failure of one collector must not stop the others.
6. Extensible: New collectors should be addable without rewriting the core.
7. Explainable: Findings should explain what was observed and what remains uncertain.
8. Privacy-first: No telemetry upload or secret collection.

## 3. MVP Scope

### In scope

- Host resource monitoring.
- Process discovery.
- Listening port discovery.
- Process-to-port correlation.
- Docker container and image discovery.
- Filesystem and disk usage analysis.
- Project discovery from configured directories.
- Basic dependency and relationship graph.
- Health checks and diagnostics.
- Historical snapshots.
- SQLite persistence.
- CLI with JSON output.
- Live terminal dashboard (`forge top`).
- Local read-only JSON API and web dashboard (`forge dashboard`).

### Out of scope

- Automatic process termination.
- Automatic Docker cleanup.
- Automatic file deletion.
- Kernel extensions.
- Packet inspection.
- Remote machine management.
- Cloud-hosted control plane.
- Autonomous AI remediation.
- Mutating actions from the dashboards (P2; see section 9a).

## 4. High-Level Architecture

```text
             +----------------------+
             |      Forge CLI       |
             | inspect / health     |
             | disk / docker        |
             +----------+-----------+
                        |
                 Application API
                        |
             +----------v-----------+
             |      Forge Core      |
             | Config / Lifecycle   |
             | Orchestration        |
             +----------+-----------+
                        |
          +-------------+-------------+
          |             |             |
     +----v----+   +----v----+   +----v------+
     |  Host   |   | Docker  |   | Project   |
     |Collector|   |Collector|   | Collector |
     +----+----+   +----+----+   +----+------+
          |             |             |
          +-------------+-------------+
                        |
              Normalized Data Model
                        |
             +----------v-----------+
             |  Correlation Engine  |
             | Relationships / Rules|
             +----------+-----------+
                        |
             +----------v-----------+
             |     SQLite Store     |
             | Snapshots / Findings |
             | History / Metadata   |
             +----------+-----------+
                        |
             +----------v-----------+
             |  CLI / JSON Output   |
             +----------------------+
```

## 5. Repository Structure

```text
forge/
├── cmd/
│   └── forge/
│       └── main.go
├── internal/
│   ├── app/
│   ├── config/
│   ├── domain/
│   ├── collectors/
│   │   ├── host/
│   │   ├── network/
│   │   ├── docker/
│   │   ├── filesystem/
│   │   └── projects/
│   ├── correlate/
│   ├── rules/
│   ├── store/
│   ├── query/
│   ├── output/
│   ├── live/          # shared, cached live collection for dashboards
│   ├── api/           # local read-only HTTP JSON API
│   ├── tui/           # forge top
│   ├── webui/         # embeds web/dist into the binary
│   └── platform/
├── migrations/
├── web/               # web dashboard frontend (React, TypeScript, Vite)
├── testdata/
├── docs/
│   └── platform-notes.md
├── scripts/
├── go.mod
└── README.md
```

## 6. Core Components

### A. Host Collector

Responsible for collecting:

- Operating system information.
- CPU count and utilization.
- Total and available memory.
- Process information.
- Filesystem information.

Process attributes:

- PID
- Parent PID
- Name
- Executable path (when accessible)
- CPU utilization
- RSS memory
- Start time

A PID can be reused. Process identity must account for process start time.

CPU utilization requires two samples separated by an interval (default 500 ms). This interval is part of the inspection latency budget.

Unprivileged visibility on macOS (measured; see `docs/platform-notes.md`):

- All PIDs, PPIDs, UIDs, names, start times, and executable paths are visible (`sysctl kern.proc.all`, `proc_pidpath`).
- RSS, CPU time, and working directory via `proc_pidinfo` are visible only for processes owned by the current user.
- RSS and CPU time for other users' processes come from one invocation of `/bin/ps` (setuid root), so Forge itself needs no privilege.
- Working directory for other users' processes is recorded as `unknown (permission)`, never as empty or absent.

libproc is called through `purego` so Forge builds with `CGO_ENABLED=0`. Hand-written struct layouts are verified by a cgo-tagged test against the system headers.

### B. Network Collector

Responsible for discovering:

- Listening TCP ports.
- Listening UDP sockets where supported.
- Local addresses.
- Associated processes and PIDs where accessible.

Forge must distinguish unavailable information from confirmed absence.

Primary source: the kernel socket table (`net.inet.{tcp,udp}.pcblist_n` sysctls), which lists every user's sockets with owning PIDs without root. Its record structs are private XNU types, so every record length is validated and any mismatch falls back to `lsof` (current user's sockets only) with a warning. macOS restricts the table to the caller's own sockets when Forge is launched by an unsigned program (e.g. `go run`). Forge detects this from the header's socket count, falls back to `lsof`, and reports it. `netstat` is not used. Details: `docs/platform-notes.md` sections 4 and 4a.

A listener without an attributable owner is reported with owner `unknown (permission)`. Bind probes are not allowed: they change system state.

The MVP does not require packet capture or deep packet inspection.

### C. Docker Collector

Responsible for discovering:

- Active Docker context.
- Containers.
- Images.
- Container status.
- Published ports.
- Mount metadata.
- Resource usage when available.

Requirements:

- Respect the active Docker context.
- Never switch contexts automatically.
- Support Docker-compatible engines such as Docker Desktop and Colima.
- Never perform destructive Docker operations.

Published ports: on the host, a container's published port is held by the engine's forwarder (`com.docker.backend` / vpnkit on Docker Desktop, the Lima host agent or SSH forwarder on Colima), not by a process related to the container. The collector records the engine forwarder process names for the active context so the correlation engine can attribute those host listeners to containers via the Engine API's port bindings.

### D. Project Collector

Discovers projects under configured roots.

Possible project markers:

- `.git`
- `go.mod`
- `pyproject.toml`
- `package.json`
- `Cargo.toml`
- `Makefile`

Do not recursively scan the entire home directory by default.

Exclude generated and dependency directories such as:

- `node_modules`
- `.git/objects`
- `.venv`
- `vendor`
- build output directories

### E. Correlation Engine

The correlation engine connects independent observations.

Examples:

- A project directory is associated with a process using its working directory.
- A container publishes a particular host port.
- A process owns a listening socket.
- A project appears to depend on a local database.
- A container has stopped since the previous snapshot.

Every relationship should include evidence and confidence.

Do not infer relationships solely from similar names.

Implemented links and their confidence (`internal/correlate`):

| Link | Evidence | Confidence |
|---|---|---|
| process owns listener | kernel socket table / lsof PID | high |
| process in project | executable inside the project | high |
| process in project | working directory inside the project | medium |
| process in project | nearest linked ancestor process (up to 8 levels) | low |
| container in project | Compose `project.working_dir` label inside the project | high |
| container in project | bind mount from inside the project | medium |
| container publishes host port | Engine API port binding (running containers only) | high |
| host listener forwards to container | port published by a running container **and** listener owned by the engine's forwarder process | high |

The most specific (longest) project root wins for nested projects. A forwarder name alone (Colima's is `ssh`) never links a listener to a container.

Known limits:

- A process's working directory frequently differs from its project (IDE-launched processes, `npm run`, `go run` temp binaries). Processes that cannot be linked by working directory or executable path under a project root remain unlinked.
- Port-to-container links come from the Engine API port bindings joined to the host listener owned by the engine's forwarder, not from socket ownership alone.

### F. Rules Engine

The rules engine produces deterministic health findings.

Examples:

- A configured local dependency is unavailable.
- A container is unhealthy.
- An expected port is held by an unexpected or unknown process.
- A monitored directory has grown beyond its configured threshold since the previous snapshot.
- A development service is not listening on its expected port.

Rules that depend on expectations (dependencies, expected ports, monitored directories) read them from the configuration file (section 7a). Without configured expectations they produce no findings.

Each finding contains:

- Finding ID: `<rule-id>:<short hash of the subject entity key>`, stable across runs for the same problem on the same entity
- Rule ID
- Severity
- Title
- Explanation
- Evidence
- Confidence
- Suggested next diagnostic step

Avoid opaque health scores in the MVP.

Implemented rules (`internal/rules`): `expectation.not-listening`, `expectation.unexpected-owner`, `expectation.owner-unknown` (info, when the owner is not visible), `container.unhealthy`, `container.restarting`, `container.exited-with-error` (info), `disk.low-space` (warning below 10% free, error below 5% or 5 GiB; the read-only system volume is skipped), `memory.pressure` (kernel-reported), `directory.growth` (only between two complete measurements). Rules whose input collector failed produce no findings.

## 7. Storage Design

Use SQLite for the single-machine MVP.

Initial tables:

- `schema_migrations`
- `host_snapshots`
- `process_snapshots`
- `listening_ports`
- `container_snapshots`
- `projects`
- `findings`
- `relationships`
- `collector_runs`

Requirements:

- Transactional collection writes.
- Indexed timestamps and entity identifiers.
- Configurable retention.
- Database size visibility.
- Graceful recovery after interrupted collection.

Do not persist secrets, environment variable values, file contents, or full command lines by default.

Snapshot policy: every collecting command (`inspect`, `health`, `ports`, `docker`, `disk`) writes one snapshot per run inside a single transaction. There is no daemon in the MVP, so history is sparse; queries over history must report snapshot count and gaps.

## 7a. Configuration

User-level YAML at `~/.config/forge/config.yaml` (file mode 0600). Sections:

- `projects`: roots, max depth, exclusions.
- `monitored_dirs`: paths and growth thresholds.
- `expectations`: named services with expected port and optional owner (process name or `docker`) or project.
- `retention`: days and maximum database size.

The schema is versioned; `forge doctor` validates it and reports unknown keys as warnings. See product_definition.md section 7a for an example.

## 8. Collector Interface

A possible Go interface:

```go
type Collector interface {
    Name() string
    Collect(ctx context.Context) (CollectionResult, error)
}

type CollectionResult struct {
    CollectedAt time.Time
    Records     []Record
    Warnings    []CollectorWarning
}
```

This is illustrative. Prefer typed collector outputs if they make the code safer than a generic record representation.

Every collector must support cancellation, timeouts, partial results, and independent testing.

## 9. CLI Design

Initial commands:

```bash
forge version
forge inspect
forge inspect --json
forge health
forge projects
forge ports
forge docker
forge disk
forge history --since 24h
forge explain <finding-id>
forge doctor
```

CLI requirements:

- Human-readable output by default.
- Stable JSON output.
- Predictable exit codes: 0 success, 1 failure, 2 usage error, 3 `forge health` found warnings or errors.
- Clear warnings.
- No hidden side effects.

Dashboard commands:

```bash
forge top [--interval 2s]
forge dashboard [--port 0] [--no-open]
```

## 9a. Dashboards and Local API

```text
 collectors ──► live (cache, min interval) ──► store (≤ 1 snapshot / 5 min)
                    │
        ┌───────────┴────────────┐
        ▼                        ▼
   internal/tui            internal/api (127.0.0.1, token)
   forge top                     │
                                 ▼
                          web/ (React app, embedded build)
```

### Live collection (`internal/live`)

- One shared service runs the collectors on demand and caches the result. Requests within the minimum interval (default 2 s) reuse the cache, so many open views never multiply collection cost.
- Live views persist at most one snapshot every 5 minutes, so leaving a dashboard open gives useful history without bloating the database. Monitored directories are re-measured only when saving.
- Collection is on demand only: with no requests, nothing runs (measured: 0.0% CPU, ~30 MB RSS idle).
- Concurrent requests share one in-flight collection, which is detached from any single request so one cancelled request cannot fail the others.

### Local API (`internal/api`)

- Read-only `GET` endpoints that return exactly the JSON documents the CLI prints with `--json` (same envelope, same schema version, same builders in `internal/report`): `/api/v1/inspect`, `/processes`, `/ports`, `/docker`, `/projects`, `/disk`, `/health`, `/findings/{id}`, `/history?since=`, `/status`. `doctor` stays CLI-only because it may create the config file. See `docs/json-contract.md`.
- Binds `127.0.0.1` only. A random 256-bit token is generated per run and required in the `X-Forge-Token` header on every `/api` request. The browser receives it in the URL fragment (`/#token=…`), which is never sent to the server or in `Referer`; the page keeps it in session storage. Requests whose `Host` header is not `127.0.0.1:<port>` or `localhost:<port>` are rejected, which blocks DNS-rebinding attacks. No CORS headers.
- No endpoint mutates the machine in the MVP.

### Web frontend (`web/`)

- React, TypeScript, and Vite in its own folder with its own `package.json`. In development, Vite's dev server proxies `/api` to a running `forge dashboard --dev`.
- For releases, `npm run build` output (`web/dist`) is embedded into the forge binary with `go:embed` (`internal/webui`), so users still install one binary and need no Node.js. Building Forge without the frontend falls back to a page explaining how to build it.
- No external requests: no CDN, web fonts, or analytics.
- Views: Overview (stat tiles with meters, findings, top processes, running containers), Processes, Ports, Containers, Projects (sortable, filterable tables), Findings (evidence panel from `/findings/{id}`), History (time range presets above small-multiple line charts from `/series`, plus first-vs-last changes). Deep links: `/?tab=History`.
- Charts follow the dataviz method: one series per chart (no legend, no dual axes), 2px line with a 10% area wash, hairline grid, end label, crosshair + tooltip with the same readout from the keyboard, a table view, and lines that break across missing snapshots. Severity uses the fixed status colors always paired with an icon and a label. Light and dark use the palette's own steps (OS setting or the theme toggle).

### Terminal dashboard (`internal/tui`)

- Built with Bubble Tea **v2** (`charm.land/bubbletea/v2`, `charm.land/lipgloss/v2`), chosen over hand-rolled terminal handling for its keyboard, resize, and testing support.
- Not v1: Bubble Tea v1's package `init()` queries the terminal (OSC 11 background color, cursor position) whenever stdout is a TTY and waits up to 5 s per query for an answer. In a single-binary CLI that delayed and polluted every command, not just `forge top`. v2 has no `init()`; verified with a pseudo-terminal that never answers queries.
- Reads from `internal/live`; renders the same documents as the CLI (`internal/report`). Tabs: Overview, Processes (sort, filter), Ports, Containers, Projects (active by default), Findings (evidence on enter).
- When stdout is not a terminal, `forge top` prints `forge inspect` once instead.
- Actions use the same `internal/actions` planner in-process: a key opens the server-built preview; only `y` confirms (Enter never does); the result is shown and the live cache is invalidated. `--read-only` disables actions.

### Actions (`internal/actions`)

Two steps, always: **preview** builds a plan (what will happen, to exactly which process identity, container ID, or files, with warnings) and stores it in memory with a random ID and a 2-minute expiry; **execute** takes that ID, re-checks identity immediately before acting (PID + start time; container ID; file still present), performs the action, and writes an audit record (`actions` table). Plans are single-use. Refused outright: other users' processes, PID 1, Forge itself and its parent, and session-critical processes (loginwindow, WindowServer). Process stop is SIGTERM; force stop (SIGKILL) is a separate action with its own preview. Files are moved to the Trash, never deleted in place.

## 10. Security and Privacy

- Local-only storage in the MVP.
- No telemetry upload.
- No root daemon requirement.
- No environment variable value collection.
- No credential collection.
- Redact sensitive paths in shareable reports.
- No shell execution based on untrusted input.
- No automatic deletion or cleanup.
- The local API listens on 127.0.0.1 only, requires a per-session token, and validates the `Host` header (section 9a).

Any future mutating action must include a preview, explicit confirmation, and an audit record.

## 11. Performance Targets

Initial hypotheses to validate on a real Mac:

- `forge inspect` completes in under 3 seconds in a representative environment.
- Core memory consumption remains below 100 MB under normal inspection.
- Optional background collection averages below 1% CPU over a representative 10-minute run.
- Failed collectors do not prevent unrelated collectors from succeeding.
- Storage growth remains bounded through configurable retention.

These are engineering targets, not existing performance claims.

## 12. Testing Strategy

### Unit tests

- Domain validation.
- Correlation logic.
- Rule evaluation.
- Redaction.
- Configuration validation.
- SQLite repositories.

### Integration tests

- Docker Engine API fixtures.
- Fake process outputs.
- Temporary project directories.
- Database migration and recovery.
- CLI output and exit codes.

### macOS system tests

- Process discovery.
- Listening socket discovery.
- Docker Desktop.
- Colima.
- Permission limitations.
- Large project trees.
- Docker daemon unavailable.

### Failure scenarios

- Collector timeout.
- SQLite locked.
- Disk full.
- Docker stops during collection.
- Process exits during sampling.
- PID reuse.
- Malformed command output.

## 13. Delivery Phases

### Phase 0 — Foundation

- Go module.
- CLI skeleton.
- Configuration.
- Logging.
- SQLite migrations.
- Collector interfaces.

### Phase 1 — Local Inspection

- Host collector.
- Process collector.
- Port collector.
- Docker collector.
- Filesystem collector.

### Phase 2 — Intelligence

- Project discovery.
- Relationship graph.
- Deterministic rules.
- Explainable findings.

### Phase 3 — Historical Analysis

- Periodic collection (per-user launchd agent, no root).
- Snapshot comparisons.
- Resource trends.
- Retention policies.

### Phase 4 — Dashboards

- Live collection service and local read-only API.
- `forge top` terminal dashboard.
- `forge dashboard` web frontend.

### Phase 5 — Safe Actions (P2)

- Cleanup recommendations.
- Dry-run plans.
- Explicitly approved actions from the dashboards, with preview, confirmation, and audit records.

## 14. Definition of Success

Forge succeeds when a developer can inspect a real Mac, understand the relationships between projects, processes, ports, containers, and resources, and diagnose common local development problems accurately.

It must achieve this without modifying the machine or becoming a resource burden itself.
