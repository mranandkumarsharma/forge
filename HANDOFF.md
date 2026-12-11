# Forge — Handoff

Everything a new contributor (person or AI agent) needs to pick up Forge
without the original conversation. Written 2026-12-12 at commit `ae2b169`.

Read this first, then `Agent.md` (engineering rules), `architecture.md`, and
`product_definition.md`. Measured facts live in `docs/`.

---

## 1. What Forge is

A macOS developer-environment tool, written in Go, with a terminal UI and a
local web dashboard. It answers questions Activity Monitor cannot:

- Which process owns port 3000, and which repo started it?
- Is my Postgres the thing on 5432, or is something else squatting there?
- Which containers belong to which project, and are they healthy?
- What changed since yesterday? Where did my disk space go?

It connects **projects ↔ processes ↔ ports ↔ containers**, turns that into
**evidence-backed findings**, and lets the user **act** on them (stop, start,
restart, free a port, clean up) — always after a preview and a confirmation.

**Owner:** GitHub `mranandkumarsharma` (private repo
`github.com/mranandkumarsharma/forge`). Module path
`github.com/mranandkumarsharma/forge`.

---

## 2. Current state

| Area | State |
|---|---|
| MVP (product_definition.md §12, 12 criteria) | Done, all pass — evidence in `docs/acceptance.md` |
| Interactive features (actions, project home, zero-config health, cleanup, notifications) | Done |
| Start projects + logs, HTTP health checks, per-project usage, menu bar app | Done |
| `forge top` actions (stop / free port / container / start project / open) + log pane | Done |
| Project environments: `forge.yaml`, `up/down/status/init`, `check [--fix]`, `mark/diff` | Done (docs/environments.md); **Compose services untested against a real engine**; not in the web dashboard |
| Signed release, Homebrew | **Blocked**: needs Apple Developer ID; Homebrew needs public repo or token |
| Docker Desktop / OrbStack | **Untested** (only Colima 0.10.3 + Docker 29.5.2 tested) |
| CI | GitHub Actions; last confirmed green run was `0b70fae`. The run for `ae2b169` was in progress at handoff — check with `gh run list --limit 1` |

Branches: `main` (all work). `phase0-foundation` is kept identical to `main`
(fast-forwarded each push); it can be deleted.

---

## 3. The user's machine (as left)

- `~/bin/forge` — installed build (via `make install`).
- Background agent **installed and running**: `~/Library/LaunchAgents/dev.forge.agent.plist`,
  runs `~/bin/forge agent run` every 60 s. State: `~/Library/Application Support/Forge/agent.json`,
  log: `~/Library/Application Support/Forge/agent.log`.
- Config: `~/.config/forge/config.yaml` (defaults; **no expectations configured yet** — the user
  should Watch services from the dashboard's Projects tab).
- Database: `~/Library/Application Support/Forge/forge.db` (schema version 8).
- Logs of processes Forge starts: `~/Library/Logs/Forge/<project>-<name>.log` (`$FORGE_HOME/logs` when set).
- Docker: Colima, context `colima` active (the user created it). No containers at handoff.
- ForgeBar (menu bar app) is **built but not installed** (`make menubar-install` to install).
- Node v26 / npm 11 via nvm; Go 1.27.5 (Homebrew); Swift 6.4 (Xcode CLT).

---

## 4. Build, run, test

```bash
make                 # web/ → internal/webui/dist, then ./forge (CGO_ENABLED=0)
make install         # copies to ~/bin/forge SAFELY (new file + rename; see §8 gotcha 6)
make check           # gofmt, go vet, go test -race, web typecheck + lint + tests
make smoke           # real binary from a shell (+ Docker checks if an engine is reachable)
make failure         # SIGKILL mid-save, concurrent commands, Docker absent, corrupt files
make demo            # the 6 product demo scenarios with disposable fixtures
make bench           # Go benchmarks + CLI latency/memory
make menubar         # build ForgeBar.app into build/
make menubar-install # copy to ~/Applications and open
```

Frontend dev: `./forge dashboard --port 7777 --no-open`, then `cd web && npm run dev`, open the
Vite URL with the printed `#token=…` appended (Vite proxies `/api` with `changeOrigin`).

Run tests that need real visibility from a **shell**, not `go run`/`go test` — see §8 gotcha 1.

---

## 5. Commands

| Command | Purpose |
|---|---|
| `forge version` / `forge doctor [--json]` | Version; checks platform, config, DB integrity, socket visibility, Docker |
| `forge inspect [--top N] [--json]` | Host, top processes, TCP listeners, containers, volumes |
| `forge ports [--udp] [--port N] [--json]` | Listeners with owners (all users, no root) |
| `forge docker [--running] [--json]` | Engine, containers, images, volumes |
| `forge projects [--active] [--json]` | Projects with linked processes, ports, containers |
| `forge disk [--json]` | Volumes + monitored directory sizes |
| `forge health [--json]` | Findings; **exit 3** when warnings/errors exist |
| `forge explain <id or short-id> [--json]` | Evidence behind a finding |
| `forge history [--since 90m\|24h\|7d] [--json]` | First-vs-last changes in a window |
| `forge init [--write]` | Draft forge.yaml |
| `forge up` / `forge down [service...]` | Start / stop forge.yaml services after a preview |
| `forge status [--json]` | Services vs forge.yaml; exit 3 unless all running |
| `forge check [--fix] [--json]` | What stops the project from running; exit 3 on problems |
| `forge mark` / `forge diff` | Save a known-good state / show what changed since |
| `forge top [--interval 2s] [--read-only]` | Live TUI with confirm-first actions |
| `forge dashboard [--port N] [--no-open]` | Local web UI on 127.0.0.1 |
| `forge agent install\|uninstall\|status\|test\|run` | Background notifications (launchd) |

Exit codes: 0 ok, 1 failure, 2 usage, 3 health found problems.

`FORGE_HOME=<dir>` relocates config and database (tests/demos use it — never touch the
user's real data in tests).

---

## 6. Architecture map

```
cmd/forge/main.go            entry; signal-aware context → internal/app
internal/app/                CLI commands only: flags, text printing, session (config+store)
internal/engine/             Gather (run collectors), Correlate, Analyze (+ rules), Plan/Options
internal/collectors/         runner.go: concurrent tasks, timeouts, panic isolation
  host/                      CPU count, memory (kern.memorystatus_level), pressure
  process/                   sysctl + libproc (purego) + /bin/ps fallback; 2-sample CPU
  network/                   kernel socket table (pcblist_n) decoder; lsof fallback
  docker/                    Engine API over unix socket; GET-only collector; Control (mutations),
                             DiskUsage (/system/df), ContainerLogs (demux)
  filesystem/                mounts (getfsstat) + bounded directory measurement
  projects/                  marker-based discovery (reads each dir once)
  httpcheck/                 local-only health URL requests
internal/correlate/          process↔project, listener↔process, listener↔container (forwarder), container↔project
internal/rules/              deterministic findings (see §7)
internal/report/             JSON document builders shared by CLI and API (single source of truth)
internal/store/              SQLite (modernc, pure Go): migrations, snapshots, retention, history,
                             series, findings, audit log (actions), project usage
internal/live/               cached, single-flight collection for long-running views
internal/api/                local HTTP API + security middleware + home/logs/watch/cleanup handlers
internal/actions/            the ONLY code that changes the machine: preview → confirm → execute → audit
internal/cleanup/            reclaimable-space scanner; items moved to Trash
internal/discover/           suggestions (expectations) + runnables (start commands) from project files
internal/runner/             starts runnables detached, logs, registry (started.json)
internal/toolchain/           runtime versions project files ask for vs installed
internal/devenv/              forge.yaml: parse, order, status, draft (read-only)
internal/projcheck/           forge check
internal/baseline/            forge mark/diff: capture and compare project states
internal/agent/              launchd agent: plist, install/uninstall, state, notifications (osascript)
internal/gitinfo/            branch (reads .git/HEAD) + change count (git status, cached)
internal/launch/             open project in editor / Finder / Terminal
internal/tui/                forge top (Bubble Tea v2)
internal/webui/              go:embed of web/ build output (dist/.keep placeholder)
internal/platform/           paths, OS version; macos/ = purego libproc bindings (+ cgo layout check)
internal/config/             config.yaml load/validate; comment-preserving edits (AddExpectation…)
internal/domain/             core types (no deps on other packages)
migrations/                  0001…0008 SQL, embedded
web/                         React 19 + TypeScript + Vite 8; vitest + Testing Library; eslint
macos/ForgeBar/              Swift/AppKit menu bar app reading agent.json
scripts/                     smoke, failure, demo, bench-cli, bench-dashboard
docs/                        platform-notes, json-contract, performance, limitations, acceptance
```

Data flow: collectors → `store.Snapshot` → `correlate.Build` → `rules.Evaluate` →
`report.Build*` → CLI text / `--json` / API (identical JSON by construction).

---

## 7. Behaviour reference

**Correlation confidence:** exe inside project = high; working dir inside project = medium;
linked ancestor process = low; compose working_dir = high; bind mount = medium. A forwarder
name alone (Colima's is `ssh`) never links a port to a container — the port must also be
published by a running container. Project roots are matched by configured **and**
symlink-resolved path (macOS `/var`, `/tmp` → `/private/...`).

**Rules:** `expectation.not-listening`, `expectation.unexpected-owner`, `expectation.owner-unknown`
(info), `expectation.unhealthy` (health URL), `container.unhealthy`, `container.restarting`,
`container.exited-with-error` (info), `disk.low-space` (warn <10%, error <5% or <5 GiB; read-only
system volume skipped), `memory.pressure`, `directory.growth` (only between complete measurements).
Rules whose collector failed produce nothing. Finding ID = `<rule>:<6 hex of subject>`, stable.

**Actions (internal/actions):** kinds `process.stop|kill`, `container.stop|start|restart`,
`port.free`, `project.stop`, `project.start`, `cleanup`, `env.up`, `env.down`, and
`project.repair` (CLI only: `PreviewRepairs`, not reachable from the API). Preview builds a plan (2-min TTL,
single use); execute re-verifies identity (PID + start time ms; container ID; file exists;
command binary on PATH) and records to the `actions` table. Refused: other users' processes,
PID ≤ 1, Forge and its parent, `launchd/loginwindow/WindowServer/kernel_task`. `port.free` on a
Colima port stops the **container**, not the forwarder. `project.stop` stops only processes that
own listening ports + running containers (editors/shells in the folder are listed, not stopped).
`project.start` only runs commands discovered from the project's files, chosen by ID.

**API security:** 127.0.0.1 only; 256-bit per-run token in `X-Forge-Token` (delivered to the
browser in the URL fragment, then sessionStorage); Host must be `127.0.0.1:<port>` or
`localhost:<port>` (DNS rebinding); POST only to `/api/v1/actions/*`, `/open`, `/watch`,
`/cleanup/scan`, and only with `Content-Type: application/json`; no CORS; strict CSP.

**Endpoints:** GET `status, inspect, processes, ports, docker, disk, projects, health,
findings/{id}, history, series, actions/history, home, cleanup, logs`; POST `actions/preview,
actions/{id}/execute, open, watch, cleanup/scan`. Envelope + compatibility rules:
`docs/json-contract.md`.

**Live/dashboard:** 2 s cache, shared in-flight collection, saves ≤ 1 snapshot / 5 min,
re-walks directories and projects only when saving.

**Storage:** snapshots keep only port owners, project members, top 25 CPU + top 25 memory
processes (~22 KiB each); `snapshots.process_count` holds the total; `project_usage` holds
per-project CPU/memory. Retention: age (14 d) + size (200 MiB), oldest first, newest kept,
incremental vacuum.

---

## 8. macOS gotchas (each cost real debugging time — do not rediscover)

1. **Socket table restriction.** A process launched by an *unsigned* binary (incl. `go run`,
   `go test`, any Go-built wrapper) sees only its own sockets in `pcblist_n`, and `netstat`
   under such a parent prints nothing. Forge detects it (header count vs records), falls back
   to lsof, and `forge doctor` warns. `go test` therefore always exercises the restricted path;
   `scripts/smoke.sh` covers the real path.
2. **pcblist_n structs are private** (not in the SDK), `#pragma pack(4)`. Offsets in
   `internal/collectors/network/pcblist.go`; every record length is checked, mismatch → lsof.
3. **Host CPU tick counters update ~once per second**, so short samples read zero. Host CPU =
   sum of per-process CPU / cores.
4. **proc_pidinfo task times are mach ticks on Apple silicon** → convert with mach_timebase_info.
5. **Bubble Tea v1's `init()` queries the terminal** (OSC 11, cursor position) on every program
   start with a TTY, stalling every command up to 5 s. Use **v2** (`charm.land/bubbletea/v2`).
6. **Never overwrite a running/installed binary in place** (`cp` onto `~/bin/forge`): macOS's
   cached code signature mismatches and the next run is SIGKILLed (exit 137) — this breaks the
   agent. Write a new file and `mv` it (`make install` does this).
7. **launchd rejects `<true></true>`** in plists (bootstrap: "5: Input/output error") though
   `plutil -lint` accepts it. Booleans must be `<true/>`. "Input/output error" also means
   "already loaded" or "file missing".
8. **Notifications** come through osascript, so macOS lists them under "Script Editor".
9. **`/bin/ps` is setuid root**: use it for other users' RSS/CPU without Forge needing root.
10. **`__MACOSX` folders** (zip metadata) contain fake `.git` dirs — always skipped.
11. **Agent/launchd PATH is minimal**; the runner augments PATH with Homebrew, Volta, bun, etc.
12. **Without cgo, os/user can't resolve regular accounts** → numeric UIDs shown for other users.
13. **Run dev builds with `FORGE_HOME` set.** A build with a new migration upgrades the user's real
    database, and the installed older `forge` (and its agent) then refuses to open it.

---

## 9. Conventions

- **Commits contain no AI attribution.** No `Co-Authored-By: Claude`, no "Generated with" lines —
  the owner wants only their name (history was rewritten once to enforce this).
- Read-only by default; any change goes through `internal/actions` (preview, confirm, re-check,
  audit). Agent.md §2 is the rule.
- Never fabricate: unknown is `null`/`?`, never zero. Rules skip when their input is missing.
- Dashboards contain no logic: they render `internal/report` documents.
- Tests must not depend on the user's machine state or touch real data (use `FORGE_HOME`,
  temp dirs, fakes). Real-system tests adapt (e.g. restricted socket table) rather than skip.
- `gofmt`-aligned code breaks exact-string edits; edit by pattern or with the Edit tool.
- Keep `docs/` truthful: measured numbers only, limitations listed.

---

## 10. Known limitations (full list: docs/limitations.md)

- Working dirs of other users' processes are hidden (no root).
- Logs only for processes Forge started (and containers).
- History keeps a subset of processes per snapshot.
- Docker Desktop / OrbStack / Intel Macs / other macOS versions untested.
- ForgeBar and forge are unsigned.

---

## 11. Recommended next work (in order)

1. **Confirm CI for `ae2b169`** (`gh run list --limit 1`); fix if red.
2. ~~Start + Logs in `forge top`~~ — done: `S` on Projects (chooser when several commands),
   `L` on Processes/Containers/Projects opens a following log pane (works with `--read-only`).
3. **Docker Desktop and OrbStack testing** — verify forwarder process names in
   `docker.Forwarders` (`com.docker.backend`, OrbStack unknown) and port attribution.
4. **Signed + notarized build and a Homebrew tap** — needs an Apple Developer ID and a decision
   on repo visibility. Signing also removes the unsigned-parent socket restriction for forge.
5. **Start ForgeBar at login** (SMAppService or a LaunchAgent) and an update channel.
6. **Environments:** run a Compose service end to end on a real engine; add up/down to the web
   dashboard (`env.up` can outlast the API's 90 s write timeout, so execute it asynchronously).
7. **Restart-on-crash for started projects** (opt-in) and port-conflict guidance on start.

---

## 12. Quick verification after picking this up

```bash
cd ~/Documents/Forge
make check && make smoke        # expect all green
~/bin/forge agent status        # expect Installed true, Running true
~/bin/forge doctor              # expect no [fail]
gh run list --limit 3           # CI
```
