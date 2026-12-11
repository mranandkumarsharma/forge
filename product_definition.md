# Forge — Product Definition

**Status:** Initial Product Definition  
**Version:** 0.1  
**Platform:** macOS-first  
**Category:** Local Developer Environment Observability

## 1. Vision

Forge gives developers a trustworthy, understandable view of their local development environment.

A developer should be able to answer:

- What is running on my machine?
- Which project owns this process?
- What is consuming my CPU, RAM, and disk?
- Which local dependencies are unhealthy?
- Why is a service not reachable?
- What changed since yesterday?
- What should I investigate next?

Forge turns scattered system commands and tools into one coherent, evidence-backed view.

## 2. Problem Statement

Modern development environments accumulate state across:

- Processes and background services.
- Docker Desktop, Colima, containers, images, and volumes.
- Databases, caches, queues, and development servers.
- Multiple Git repositories and language toolchains.
- Build caches and package caches.
- Listening ports and local dependencies.

Developers often combine `ps`, `lsof`, `df`, Docker commands, Activity Monitor, and application logs to understand what is happening.

The underlying problem is not a lack of metrics. It is a lack of context connecting projects, processes, ports, containers, and resources.

## 3. Target User

### Primary user

A developer working on macOS who:

- Runs several repositories and local services.
- Uses Docker Desktop or Colima.
- Works with Go, Python, C++, JavaScript, or similar stacks.
- Encounters port conflicts and resource pressure.
- Wants faster diagnosis of local development issues.
- Is comfortable with a terminal.

### Secondary users

Potential later audiences:

- Small engineering teams.
- Developers running multiple local services.
- Technical leads diagnosing development environment inconsistencies.

The first version targets individual developers, not enterprise fleet management.

## 4. Jobs to Be Done

1. Understand what is running in my development environment.
2. Identify which process owns a port.
3. Find why a local dependency or service is unhealthy.
4. Understand unexpected CPU, memory, and disk consumption.
5. Track changes across development sessions.
6. Get safe, evidence-backed diagnostic guidance.

## 5. Product Principles

- Local data remains local by default.
- Read-only observation comes before mutation.
- Evidence before explanation.
- Unknown information must remain unknown.
- CLI-first design. Dashboards present the same data; they never compute anything the CLI and JSON output cannot show.
- Lightweight collection.
- Integrate with existing tools rather than replacing them.
- Never perform destructive actions automatically.

## 6. MVP User Experience

### First run

The user installs or builds Forge and runs:

```bash
forge doctor
```

Forge reports:

- Operating system and architecture.
- Available collectors.
- Docker availability and active context.
- Permission limitations.
- Configuration and database locations.

No cloud account or root daemon is required.

### `forge inspect`

Displays:

- Host resource summary.
- Top processes by CPU and memory.
- Listening ports and their owning processes, for all users, without root (from the kernel socket table). If that source is unavailable, Forge falls back to the current user's sockets and says so.
- Running containers.
- Collector warnings.

### `forge health`

Displays evidence-backed findings:

- A configured dependency is unavailable.
- A container is unhealthy.
- An expected port is held by an unexpected or unknown process.
- A monitored directory has grown since the previous snapshot.
- A development service is not listening on its expected port.

Rules about dependencies, expected ports, and monitored directories rely on user-declared expectations in the configuration file (see section 7a).

### `forge projects`

Shows discovered project roots and the markers used to identify them.

### `forge ports`

Shows listening ports, protocols, addresses, process names, and PIDs where available.

### `forge docker`

Shows Docker context, containers, images, and volume metadata.

### `forge disk`

Shows mounted filesystem capacity and measured usage of configured directories.

### `forge history --since 24h`

Shows resource and environment changes across a selected time window.

Snapshots are recorded whenever a collecting command runs (`inspect`, `health`, `ports`, `docker`, `disk`). Until background collection exists (P2), history is only as dense as the user's usage, and `forge history` must state the snapshot count and the gaps in the requested window rather than implying continuous coverage.

### `forge explain <finding-id>`

Shows the evidence, rule, confidence, and suggested next diagnostic steps behind a finding.

Finding IDs are stable across runs: `<rule-id>:<short hash of the subject entity key>` (for example `port.unexpected-owner:3f2a9c`). The same problem on the same entity keeps the same ID, so an ID printed by `forge health` remains valid for `forge explain`, which reads the most recent persisted occurrence.

### `forge doctor`

Checks configuration, database health, collector availability, Docker connectivity, and platform capabilities.

### `forge top` (terminal dashboard)

A live, full-screen terminal view in the style of `htop`:

- Panels for host resources, processes, listening ports, containers, projects, disks, and current findings.
- Refreshes every 2 seconds by default (`--interval`).
- Keyboard navigation between panels, sorting, and filtering (for example by project or port).
- Selecting a finding shows the same evidence as `forge explain`.
- Read-only. Works over SSH and in any terminal; degrades to plain output when stdout is not a terminal.

### `forge dashboard` (web dashboard)

Starts a local web dashboard and prints its URL:

- Served on `127.0.0.1` only, protected by a random per-session token in the URL.
- Same data as the CLI: overview, processes, ports, containers, projects, disks, findings with evidence, and history charts.
- Live refresh while open.
- Read-only in the MVP. Actions such as stopping a process or container are a later feature (P2) and will always require a preview, explicit confirmation, and an audit record.
- No external network requests, fonts, or analytics: everything is served by Forge.

## 7. Feature Priorities

### P0 — First useful release

- Host and process inspection.
- Listening-port discovery.
- Docker discovery.
- Filesystem overview.
- Configurable project discovery.
- Configuration file (section 7a).
- SQLite persistence.
- CLI and JSON output.
- Collector warnings.
- Privacy and redaction.

### P1 — Product differentiation

- Project/process/port/container correlation.
- Deterministic health rules.
- Evidence-backed findings.
- Historical snapshots (recorded on each collecting command; no daemon).
- `forge explain`.
- `forge doctor`.
- Performance benchmarks.

### P1 — Interactive (added after the MVP, at the user's request)

- **Actions with confirmation:** stop or force-stop a process, start/stop/restart a container, free a port. Each shows a preview, needs a confirm click, re-checks identity, and is written to an audit log.
- **Project-first home:** repositories as cards with their processes, ports (open in browser), containers, and git branch/changes; open in editor, Finder, or Terminal; stop everything for a project.
- **Zero-config health:** suggest expectations from `docker-compose.yml`, `package.json` scripts, `.env`, and `Procfile`; one click to start watching.
- **Cleanup center:** reclaimable space (node_modules, Docker images/volumes/build cache, language caches) with sizes; preview, confirm, files moved to the Trash.
- **Notifications:** an optional per-user launchd agent checks every minute and sends a macOS notification when a problem appears.
- **Start and logs:** start a project with a command found in its own files; view container logs and the output of processes Forge started.
- **HTTP health checks:** an expectation can carry a local health URL; a failing URL on an open port is a finding.
- **Per-project usage:** combined CPU and memory per project, live and over 24 hours.
- **Menu bar:** ForgeBar shows the open problem count and opens the dashboard.

### P1 — Dashboards (built after correlation and findings exist)

- Live terminal dashboard (`forge top`).
- Local, read-only JSON API that both dashboards use.
- Local web dashboard (`forge dashboard`), read-only.

### P2 — Future expansion

- Background monitoring (periodic collection, e.g. via a per-user launchd agent; no root).
- Configurable alerts.
- Cleanup recommendations in dry-run mode.
- Explicitly approved cleanup plans.
- Exportable diagnostic bundles with redaction.

### Not in MVP

- Autonomous AI control.
- Automatic process termination.
- Automatic cleanup.
- Kernel extensions.
- Packet capture.
- Remote fleet management.
- Cloud control plane.

## 7a. Configuration

A single user-level file, `~/.config/forge/config.yaml`, created with defaults by `forge doctor` if absent. All fields are optional. Unknown keys are warnings, not errors.

```yaml
projects:
  roots: [~/code, ~/Documents]   # never the whole home directory by default
  max_depth: 4
  exclude: [node_modules, .venv, vendor, dist, build, target]

monitored_dirs:                   # used by the directory-growth rule
  - path: ~/Library/Caches/go-build
    growth_threshold: 2GiB

expectations:                     # used by dependency and expected-port rules
  - name: postgres
    port: 5432
    owner: postgres               # process name or "docker"
  - name: web-dev
    port: 3000
    project: ~/code/webapp

retention:
  days: 14
  max_db_size: 200MiB
```

Without `expectations`, Forge does not guess which services should be running; expectation-based rules simply produce no findings.

## 8. Differentiation

Forge does not aim to provide more charts than Activity Monitor or more container controls than Docker Desktop.

Its differentiator is cross-layer local environment context.

It connects:

- Projects to processes.
- Processes to listening ports.
- Containers to published ports and mounts (a container's published port is held on the host by the engine's forwarder process, not the container; Forge must join via the Docker API, not via socket ownership alone).
- Resource observations to environment changes.
- Findings to supporting evidence.

The first release must prove that these relationships are accurate and useful.

## 9. Success Metrics

### User value

- Time to identify a port owner.
- Time to diagnose an unavailable local dependency.
- Time to identify unexpected resource consumption.
- Percentage of findings considered actionable.
- Repeat usage during normal development.

### Engineering quality

- Collector success rate.
- False-positive rate.
- Percentage of findings with traceable evidence.
- Inspection latency.
- Idle CPU and memory overhead.
- Database growth per day.
- Recovery after interrupted collection.

Do not optimize for the number of metrics collected or features shipped.

## 10. Non-Functional Requirements

- macOS-first.
- No mandatory root access.
- Local-only data storage.
- No telemetry upload.
- Read-only collection.
- Graceful handling of unavailable Docker.
- Bounded subprocesses, goroutines, and polling.
- Configurable storage retention.
- Stable JSON output.
- No secret collection.
- Lightweight CLI execution.

Initial performance hypotheses:

- Inspection under 3 seconds on a representative developer Mac.
- Core memory below 100 MB during normal inspection.
- Optional background collection below 1% average CPU over a representative 10-minute run.

All performance claims must be measured and documented.

## 11. Privacy and Safety

Forge observes potentially sensitive machine metadata.

Requirements:

- Local storage by default.
- No environment variable values.
- No credential collection.
- No shell history.
- No file contents.
- No full command lines by default.
- Redact home paths and sensitive mount paths in shareable reports.
- Make scan roots configurable and visible.
- Do not scan the entire home directory by default.
- Restrictive local database permissions.
- Explicit approval for future mutating operations.
- No automatic deletion of files or Docker volumes.

## 12. MVP Acceptance Criteria

The MVP is acceptable when a developer can:

1. Build and run Forge on a supported Mac without root.
2. Run `forge doctor` and understand collector availability.
3. Run `forge inspect` and see useful host, process, port, Docker, and disk information.
4. Discover projects within configured roots.
5. Run `forge health` and see evidence-backed findings.
6. Run `forge explain` to inspect the evidence behind a finding.
7. Consume stable JSON output.
8. Restart after interrupted collection without database corruption.
9. Use Forge when Docker is absent or stopped.
10. Verify that normal operation does not modify the machine or upload data.
11. Run `forge top` and watch processes, ports, containers, and findings update live.
12. Run `forge dashboard`, open the printed URL, and see the same data as the CLI, with history charts; the dashboard is unreachable from other machines and without the session token.

## 13. Delivery Plan

### Week 1 — Local Visibility

- Platform spike (1–2 days, throwaway code): unprivileged visibility of sockets and process working directories; `proc_pidinfo` via cgo/purego vs. `lsof` subprocess cost; CPU sampling latency. Record results in `docs/platform-notes.md`.
- Initialize Go module and CLI.
- Configuration, logging, and SQLite migrations.
- Host, process, port, and filesystem collectors.
- `forge inspect`, `forge ports`, `forge disk`.
- Unit tests and macOS smoke tests.

**Exit criterion:** Forge provides a useful, accurate machine snapshot.

### Week 2 — Developer Environment Discovery

- Docker context and container inspection, tested on both Docker Desktop and Colima.
- Published-port to host-forwarder mapping for both engines.
- Project-root discovery.
- Configuration file and validation.
- Normalized domain model.
- Collector capability and warning model.
- `forge docker`, `forge projects`, `forge doctor`.

**Exit criterion:** Forge can inspect a real development environment with partial availability handled correctly.

### Week 3 — Correlation and Diagnosis

- Project/process/port/container relationships.
- Deterministic health rules.
- Findings and evidence persistence.
- `forge health`, `forge explain`.
- False-positive testing.

**Exit criterion:** Forge accurately explains a small set of real local development problems.

### Week 4 — History and Local API

- Historical snapshots and comparisons; `forge history`.
- Retention and database size controls.
- JSON output contract frozen (schema version 1).
- Live collection service shared by the dashboards (bounded refresh, cached results).
- Local read-only JSON API (`internal/api`), with token and host checks.

**Exit criterion:** History works and every CLI view is available from the local API.

### Week 5 — Dashboards

- `forge top`: live terminal dashboard.
- `forge dashboard`: web frontend (`web/`) on the local API, built assets embedded in the forge binary.
- Dashboard tests: API contract tests, frontend component tests, terminal rendering snapshot tests.

**Exit criterion:** Both dashboards show live, accurate data matching the CLI, with no measurable effect on the machine's responsiveness.

### Week 6 — Hardening and Proof

- Benchmarks and profiling, including dashboard refresh overhead.
- Failure testing.
- Documentation and demo scenarios.

**Exit criterion:** A reproducible local demonstration with measured performance and documented limitations.

### Schedule risk

Week 3 carries the most risk: project/process correlation and Docker port correlation are the least predictable parts on macOS. The web dashboard is the largest new piece of scope. A realistic part-time estimate is 7–8 weeks. If the schedule slips, cut web dashboard polish and history chart variety before cutting correlation accuracy or failure testing. The terminal dashboard comes before the web dashboard.

## 14. Demo Scenarios

1. **Port investigation:** Run local services and identify the process owning a port.
2. **Container health:** Stop a disposable test container and inspect the resulting state.
3. **Resource growth:** Generate controlled disk usage in a test directory and compare snapshots.
4. **Partial failure:** Stop Docker during inspection and verify other collectors still work.
5. **Permission limitations:** Show how Forge reports incomplete visibility.
6. **Recovery:** Interrupt a collection and verify database consistency after restart.

Use disposable test fixtures and containers. Never perform destructive demonstrations against real user data.

## 15. Risks and Mitigations

| Risk | Mitigation |
|---|---|
| macOS visibility restrictions | Without root, other users' working directories are hidden, and the kernel socket table is restricted when Forge is launched by an unsigned program; detect and report both as `unknown (permission)` or a warning; do not require root |
| Project/process links unreliable | Working directory is often not the project (IDE launches, `npm run`, `go run`); report unlinked processes as unknown rather than guessing |
| Docker port ownership opaque | Host listeners belong to `com.docker.backend` (Desktop) or Lima's forwarder (Colima); correlate through the Engine API |
| Docker Desktop and Colima differences | Respect Docker contexts and test both |
| Noisy findings | Start with high-confidence deterministic rules |
| Expensive directory scans | Configured roots, exclusions, depth limits |
| Resource overhead | On-demand first, bounded polling later |
| Scope expansion into cleanup software | Preserve read-only boundary |
| Local web server exposure | Bind 127.0.0.1 only, per-session token, Host header check against DNS rebinding, no CORS, read-only endpoints in the MVP |
| Dashboards diverge from CLI data | Dashboards consume the same JSON contract as `--json`; no dashboard-only logic |
| Live refresh overhead and database growth | Shared cached collection with a minimum interval; live views persist at most one snapshot per 5 minutes |

## 16. Product Positioning

**Short description:**

Forge is a local developer environment observability tool that helps developers understand what is running, what is consuming resources, how their projects and services are connected, and why their local environment is unhealthy.

**Resume description after implementation:**

Built Forge, a macOS-first developer environment observability tool in Go, correlating process, port, Docker, filesystem, and project metadata into evidence-backed diagnostics with local persistence and fault-tolerant collectors.

Only include performance or reliability figures after measuring them.

## 17. Product Decision

Forge's first release is a read-only, CLI-first macOS tool with two read-only dashboards: a live terminal view (`forge top`) and a local web dashboard (`forge dashboard`).

The first proof of value is still not a dashboard. It is accurately answering real questions about a developer's machine faster than manually combining system commands. The dashboards are built after correlation and findings exist, and they present that same data.

After the MVP, actions were added at the user's request: stopping processes, controlling containers, and cleanup. Each requires a preview, explicit confirmation, an identity re-check, and an audit record. Observation remains read-only.
