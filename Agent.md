# AGENT.md — Instructions for Coding Agents

This document defines the engineering rules for AI coding agents and contributors working on Forge.

## 1. Project Identity

Forge is a local-first, macOS-first developer environment observability tool.

Its purpose is to discover and correlate:

- Processes.
- Listening ports.
- Docker containers and images.
- Project directories.
- Filesystem usage.
- Host resource consumption.

Forge provides evidence-backed diagnostics about the developer's local environment.

Forge is not a general-purpose AI agent, autonomous system optimizer, or cleanup bot.

## 2. Non-Negotiable Rules

1. Never mutate the user's machine during discovery. Collectors, correlation, rules, and reports stay read-only.
2. Change the machine only through `internal/actions`, and only after the user confirms a preview. Every action: shows exactly what it will do (process name, PID, start time, project; container ID; files and sizes), re-checks identity immediately before acting (PID + start time, container ID, file still present), and writes an audit record. Nothing runs automatically or in bulk without that confirmation. Deleted files go to the Trash. A `--yes` flag typed by the user counts as confirmation; the plan is still printed. `forge init --write` and `forge mark` only create Forge's own files and records.
   - `forge.yaml` comes from the repository, so treat it as untrusted: show every command exactly as it will run and reject text that could display differently from what it does.
   - Open files in a project only through `internal/safefile` (a pipe or an endless device must not hang Forge), run git only through `gitinfo.Run` (a repository's own settings can name programs), and give tools that Forge runs `runner.ToolEnviron()`.
   - Pass text from other programs through `output.Plain`; print command results to `env.Stdout`, which hides control characters, and only JSON to `env.Raw`.
   - A process is only stopped as part of a project on medium or high confidence, or when it is in a process group Forge started. Being started from a shell in the project is not enough.
3. Never collect secrets, environment variable values, credentials, or private keys.
4. Do not assume Linux interfaces such as `/proc` exist.
5. Do not require root for normal operation.
6. Never silently change the active Docker context.
7. Never fabricate metrics, diagnoses, or relationships.
8. Keep the correctness path deterministic; LLMs are not required.
9. Bound goroutines, subprocesses, polling intervals, and database growth.
10. Test failure paths, not just successful execution.

## 3. Technology

- Primary language: Go.
- Database: SQLite.
- Initial platform: macOS.
- Docker integration: Docker-compatible Engine API.
- Python: Optional for analytical experiments or workloads where it provides clear value.
- UI: CLI first. Then a terminal dashboard (`forge top`, Bubble Tea) and a local web dashboard (`forge dashboard`; React + TypeScript + Vite in `web/`, built output embedded in the binary).

Avoid introducing dependencies without a clear technical reason.

## 4. Architecture Rules

Follow the repository structure:

```text
cmd/forge/
internal/app/
internal/config/
internal/domain/
internal/collectors/host/
internal/collectors/network/
internal/collectors/docker/
internal/collectors/filesystem/
internal/collectors/projects/
internal/correlate/
internal/toolchain/
internal/devenv/
internal/projcheck/
internal/baseline/
internal/rules/
internal/store/
internal/query/
internal/output/
internal/live/
internal/api/
internal/tui/
internal/webui/
internal/platform/
web/
migrations/
testdata/
docs/
```

Domain types must not depend on collector implementations, CLI frameworks, or database internals.

Keep interfaces small and introduce them at meaningful boundaries.

Avoid speculative abstractions and unnecessary microservices.

## 5. Go Engineering Standards

- Run `gofmt`.
- Run `go vet ./...`.
- Run `go test ./...`.
- Pass `context.Context` to blocking operations.
- Apply timeouts to external commands and API calls.
- Close resources correctly.
- Never silently discard errors.
- Avoid package-level mutable state.
- Avoid unbounded goroutines.
- Avoid `panic` for expected runtime errors.
- Prefer typed structures over `map[string]any`.
- Use structured logs.
- Never log secrets or sensitive command arguments.

## 6. Collector Requirements

Every collector must:

- Have a stable name.
- Accept context and honor cancellation.
- Return collection timestamps.
- Return partial results and warnings when useful.
- Distinguish unsupported, unavailable, permission denied, timeout, and internal error.
- Be independently testable.
- Report collection duration and record counts.

Failure of one collector must not prevent unrelated collectors from returning results.

## 7. macOS Requirements

- Do not assume `/proc` exists.
- Do not assume all processes or sockets are visible to an unprivileged process.
- Do not assume Docker Desktop and Colima use the same storage layout.
- Do not attribute a Docker-published host port to the forwarder process as if it were the service; join through the Engine API's port bindings.
- Do not assume a process's working directory is its project.
- Clearly communicate permission limitations.
- Avoid Full Disk Access or administrator access as a default requirement.
- Keep platform-specific implementations isolated.

Test on an actual supported macOS version before claiming compatibility.

## 8. Docker Safety

- Respect the active Docker context.
- Never switch contexts automatically.
- Inspection is read-only. Container start/stop/restart and image, volume, or build-cache removal happen only through `internal/actions` after a confirmed preview.
- Never invoke prune, remove, stop, kill, or volume mutation operations.
- Treat an unavailable daemon as a warning.
- Do not claim exact disk usage unless actually measured.
- Redact sensitive host mount paths in ordinary output.

## 9. Privacy

Do not persist:

- Environment variable values.
- Passwords or tokens.
- SSH/private keys.
- Shell history.
- Full command lines by default.
- File contents.
- Git remote credentials.

Use centralized redaction utilities.

Local databases and configuration should have restrictive filesystem permissions.

No telemetry upload or analytics without explicit product approval and opt-in.

## 10. Diagnostics

Every finding must contain:

- Stable rule ID.
- Severity.
- Title.
- Explanation.
- Evidence references.
- Confidence.
- Suggested non-destructive next step.

Do not report a port conflict merely because multiple processes mention the same port. Port findings are about an expected port (from configuration) held by an unexpected or unknown owner.

Finding IDs must be stable: `<rule-id>:<short hash of the subject entity key>`.

When a field is not visible to an unprivileged process, record `unknown (permission)`; never record it as empty or absent.

Do not infer project ownership solely from matching names.

Do not present estimates as exact measurements.

If information is unavailable, say so.

## 10a. Dashboards and Local API

- Dashboards only present data available from the CLI's JSON output. No collection, correlation, or rule logic in `internal/api`, `internal/tui`, or `web/`.
- The API binds `127.0.0.1` only, requires the per-session token, and rejects unexpected `Host` headers. Never add CORS headers or bind other interfaces.
- API endpoints are `GET`, except `POST /api/v1/actions/preview` and `POST /api/v1/actions/{plan}/execute` (and the non-mutating `open` helpers). Execute only accepts a plan ID from a preview issued by the same server run, unexpired, executed at most once.
- Live views use `internal/live`; never run collectors in a tight loop per view.
- The web frontend makes no external network requests (no CDN, fonts, analytics).
- Frontend changes must pass `npm run lint`, `npm run typecheck`, and `npm test` in `web/`.

## 11. CLI Contract

Initial commands:

```bash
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
forge top
forge dashboard
```

Requirements:

- Human-readable output by default.
- Stable JSON schema.
- Predictable exit codes: 0 success, 1 failure, 2 usage error, 3 `forge health` found warnings or errors.
- Clear error and warning messages.
- No hidden side effects.

## 12. Testing Requirements

Cover:

- Docker absent.
- Docker daemon stopped.
- Permission denied.
- Collector timeout.
- Process exits during sampling.
- PID reuse.
- Malformed command output.
- SQLite locked.
- Disk full.
- Empty project roots.
- Large directory trees.
- Ignored directories.
- Redaction of sensitive data.

Tests must not depend on the developer's personal Docker containers or machine-specific paths.

## 13. Definition of Done

A change is complete only when:

- Behavior matches product scope.
- Errors and partial results are handled.
- Tests cover normal and failure paths.
- `gofmt`, `go vet ./...`, and `go test ./...` pass.
- Documentation and CLI help are updated.
- No unsafe side effects are introduced.
- Performance and privacy implications are considered.

## 14. Development Workflow

Before substantial implementation:

1. Read `architecture.md`.
2. Read `product_definition.md` (and `docs/platform-notes.md` once it exists).
3. Inspect existing code and tests.
4. Propose the smallest implementation plan.
5. Identify platform uncertainties.
6. Validate uncertain APIs with small experiments.
7. Implement in small, reviewable steps.
8. Run focused tests and then the full suite.
9. Summarize changed files, tests, limitations, and follow-up work.

Do not rewrite unrelated packages.

## 15. Product Boundary

If a feature turns Forge into an autonomous optimizer, remote fleet manager, packet analyzer, or AI agent platform, stop and request explicit scope approval.

Forge observes, correlates, and explains the developer's local environment.
