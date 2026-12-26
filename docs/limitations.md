# Known Limitations

What Forge cannot see, cannot be sure of, or has not been tested on. Each item
says how Forge reports it, so a limitation never looks like a clean result.

## Visibility without root

| Limitation | How Forge reports it |
|---|---|
| Working directory of processes owned by other users (root, system accounts) is not visible. | `cwd` is `null` / `?`; a `processes` warning gives the count. |
| CPU and memory for other users' processes come from `/bin/ps` at 10 ms CPU-time resolution, coarser than the user's own processes. | Values are shown; precision is documented here. |
| The kernel socket table is restricted to Forge's own sockets when Forge is launched by an unsigned program (`go run`, `go test`, a Go-built wrapper). | Falls back to `lsof` (current user's sockets only); `ports` warning; `forge doctor` shows `[warn] sockets`. |
| Owner names for regular accounts other than the current user show as numeric UIDs (no cgo, so no Directory Services lookup). | UID shown. |

## Correctness boundaries

- **Socket table layout is private.** The `pcblist_n` structs are not in the public macOS SDK. Forge checks every record's size and falls back to `lsof` with a warning on any mismatch, so a future macOS layout change degrades visibility but cannot produce wrong owners.
- **Process-to-project links by working directory are medium confidence.** IDE-launched processes, `npm run`, and `go run` temporary binaries often run from elsewhere; those stay unlinked rather than guessed. Links through a parent process are low confidence.
- **A listener's PID is not paired with a start time by the kernel.** If a process exits and its PID is reused between reading the process table and the socket table (milliseconds apart), the owner name could be wrong for that one sample.
- **Host CPU is the sum of process CPU divided by core count.** It excludes the kernel and processes that exit mid-sample, so it slightly understates load. (The kernel's host tick counters update about once per second and read zero over short samples.)
- **Available memory is the kernel's `memorystatus_level`**, a percentage, not a page count.
- **A crashed container's exit code is read from Docker's status text** (`Exited (N) …`), to avoid one API call per stopped container.
- **Image sizes include shared layers** (their sum overstates disk use); **volume sizes are not measured**.
- **Directory sizes are allocated blocks**, with hard links counted once and other filesystems not entered. A walk that hits its time or entry limit, or meets unreadable entries, is reported as a lower bound and never used for growth findings.
- **History keeps a subset of processes:** port owners, project members, and the top 25 CPU and memory users per snapshot. Other processes appear only in live views.
- **History is only as dense as snapshots.** Snapshots are saved by each CLI command and at most every 5 minutes while a dashboard or `forge top` is open. `forge history` reports the largest gap; charts break their lines across gaps.
- **Finding IDs are stable per rule and subject.** A problem that moves to another port or container is a new finding.

## Starting, logs, health checks

- **The dashboard link holds its access token.** Forge passes the link to macOS to open the browser, so for a moment another user of the same Mac could read it in the process list. Use `--no-open` on a shared Mac.
- **A log over 10 MiB is set aside** (as `.old`, one per command) when its command starts again. A command that never restarts can write more.
- **Logs exist only for processes Forge started** (and for containers, via Docker). macOS does not let one program read another program's output, so servers you start in your own terminal show no logs in Forge.
- **Start commands come only from the project's files** (`package.json` dev/start/serve, compose files, `Procfile`). Forge never runs a command typed into the UI. Started processes run detached in their own session and keep running after the dashboard closes.
- **Health URLs must point to this Mac.** Forge does not follow redirects to other hosts and does not keep response bodies.

## Project environments

- **`forge check` cannot tell whether migrations are pending** or whether your code works. It checks tool versions, packages, variable names, Docker, and ports.
- **Installed packages are compared with the lockfile for npm only.** For pnpm, Yarn, and Bun, Forge checks only that packages are installed.
- **Variable values are never reported or stored**, so `forge diff` can say that `.env` was edited, not what changed in it.
- **"Last working" means every service started and answered**, not that the application behaved correctly. Use `forge mark` after you have checked it yourself.
- **A service without a port** is only seen as running when Forge started it.
- **A service that detaches from its process group** is found again by its port; without one, `forge down` cannot stop it.
- **The web dashboard has no up/down buttons yet.** Use the CLI, or `u` and `d` in `forge top`.

## Not tested

- **Compose services in `forge.yaml`** are covered by tests with a fake engine only. `docker compose up --wait` has not been run by Forge against a real one.

- **Docker Desktop.** Forwarder process names (`com.docker.backend`, `vpnkit-bridge`) come from documentation. Colima 0.10.3 with Docker 29.5.2 is tested.
- **Intel Macs and macOS versions other than 27.2.** The mach timebase conversion handles Intel, but has only run on Apple silicon.
- **ForgeBar** is unsigned; macOS may ask for confirmation the first time it opens it.
- **Developer ID signed builds.** Whether a signed and notarized Forge launched by another program still sees the full socket table is unknown.
- **`tcp://` and `ssh://` Docker endpoints** are reported as unsupported.
- **The web dashboard** was checked in Chrome only (screenshots of Overview, Findings, and History in light and dark mode; other tabs by component tests).

## By design

- Forge never stops a process or container or removes files by itself. The health checks only print the next diagnostic step. Actions run after a preview and a confirmation (or `--yes`), and folders go to the Trash. Forge never switches the Docker context.
- Forge does not run programs that a project's own git settings name (filters, fsmonitor, hooks). In a repository that sets its own filters, the number of changed files is not shown; changes inside submodules are not counted.
- `Procfile` lines with hidden or control characters are not offered as start commands.
- Names with control characters are shown with `?` in text output. JSON output has the real name.
- Without `expectations` in the config file, Forge does not guess which services should be running, so `forge health` checks only containers, disk, memory, and monitored directories.
