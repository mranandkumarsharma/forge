# MVP Acceptance (product_definition.md section 12)

Checked on macOS 27.2.1, Apple silicon, unprivileged user, Colima 0.10.3 with
Docker 29.5.2, on 2026-12-11. "Automated" names the test or script that keeps
checking it.

| # | Criterion | Result | Evidence | Automated |
|---|---|---|---|---|
| 1 | Build and run without root | Pass | `make` builds with `CGO_ENABLED=0`; every command runs as an ordinary user. | `make check`, `scripts/smoke.sh` |
| 2 | `forge doctor` explains collector availability | Pass | Reports platform, config, database integrity, socket-table visibility (`[warn] sockets` when restricted), Docker context with a fix hint, and the collector list. | `internal/app` tests, `scripts/failure.sh` |
| 3 | `forge inspect` shows host, process, port, Docker, disk | Pass | p50 0.57 s, 25.5 MiB peak (docs/performance.md). | `scripts/smoke.sh` |
| 4 | Discover projects in configured roots | Pass | Marker-based, bounded, symlink-safe, skips `__MACOSX`; `forge projects` shows linked processes, ports, containers. | `internal/collectors/projects`, `internal/app` tests |
| 5 | `forge health` shows evidence-backed findings | Pass | Demo: unhealthy container, missing service, wrong owner on an expected port, directory growth; a healthy environment yields no findings. | `internal/rules` tests, `scripts/demo.sh` |
| 6 | `forge explain` shows the evidence | Pass | Evidence with sources, confidence, first/last seen, occurrences; short IDs accepted. | `internal/app` tests |
| 7 | Stable JSON output | Pass | One envelope with `schema_version`; compatibility rules in docs/json-contract.md; CLI and API share builders. | `internal/app`, `internal/api` tests |
| 8 | Restart after interrupted collection without corruption | Pass | 25 SIGKILLs during collection and saving: integrity ok, no incomplete snapshots, no orphan rows. SQLITE_FULL mid-save leaves no partial snapshot. | `scripts/failure.sh`, `internal/store` tests |
| 9 | Works when Docker is absent or stopped | Pass | Docker reported `unavailable`; processes, ports, host, disk still collected; engines that hang or drop mid-response time out cleanly. | `scripts/failure.sh`, `internal/collectors/docker` tests |
| 10 | Normal operation does not modify the machine or upload data | Pass | Code audit: file writes only to Forge's config (create-only) and database; network only to the Docker unix socket (GET only) and the dashboard's 127.0.0.1 listener; subprocesses only read-only `ps`/`lsof` and `open` for the dashboard URL. Live run: no internet sockets opened. | API tests assert GET-only; Docker tests assert GET-only |
| 11 | `forge top` updates live | Pass | Driven through a pseudo-terminal: renders, switches tabs, quits; sends no terminal queries at startup. | `internal/tui` tests |
| 12 | `forge dashboard` shows the same data, with history charts, and is unreachable from other machines and without the token | Pass | Binds 127.0.0.1 only; 401 without token, 403 for foreign Host headers (DNS rebinding), 405 for non-GET; history charts render from `/series`. | `internal/api` security tests, `web` tests |

Open items are listed in docs/limitations.md (Docker Desktop, Intel Macs, and
signed builds are untested).
