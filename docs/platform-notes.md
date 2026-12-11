# Platform Notes — macOS

Results of the week-1 platform spike. Measured, not assumed.

**Machine:** macOS 27.2.1 (build 26B131), arm64, Go 1.27.5, running as an unprivileged user (uid 501).
**Date:** 2026-12-11.
**Machine state:** 1021 processes (698 owned by the user, 322 by root or system users). No Docker engine installed.

## 1. Process enumeration

| Source | Coverage without root | Cost |
|---|---|---|
| `sysctl kern.proc.all` (`unix.SysctlKinfoProcSlice`) | All processes: PID, PPID, UID, name, start time | ~0.5 ms |
| `proc_pidpath` | All processes (698 own + 322 other) | part of ~6 ms full pass |
| `proc_pidinfo(PROC_PIDTASKINFO)` (RSS, CPU time) | **Own processes only.** Other users: `EPERM` (322/322) | part of ~6 ms full pass |
| `proc_pidinfo(PROC_PIDVNODEPATHINFO)` (cwd) | **Own processes only.** Other users: `EPERM` (322/322) | part of ~6 ms full pass |
| `/bin/ps -axo pid=,ppid=,uid=,rss=,time=,lstart=,comm=` | All processes, including RSS and CPU time. `/bin/ps` is setuid root. | ~45 ms |

**Decision:**
- Enumerate with `sysctl kern.proc.all`. Identity is (PID, start time).
- Use `proc_pidinfo` for own processes (fast, structured).
- For other users' processes, fill RSS and CPU time from one `ps` invocation, which works without Forge itself being privileged. If `ps` fails, those fields are `unknown (permission)`.
- Working directory is only available for own processes. Other users' processes always have cwd `unknown (permission)`. This is acceptable: developer services usually run as the user.

## 2. Calling libproc without cgo

`proc_pidinfo` works via `github.com/ebitengine/purego` with `CGO_ENABLED=0` (~15 µs per call).

**Decision:** use purego, so Forge builds with `CGO_ENABLED=0` and without Xcode command line tools. Struct layouts (`proc_vnodepathinfo`: 2352 bytes, cwd path at offset 152; `proc_taskinfo`) are hand-written. A cgo-tagged test (`//go:build cgo && darwin`) must check sizes and offsets against the system headers.

## 3. CPU utilization

CPU % needs two samples. With a 500 ms interval, the minimum `inspect` latency is ~0.5 s, which fits the 3 s target.

## 4. Listening sockets

| Source | Result | Cost |
|---|---|---|
| `lsof -nP -iTCP -sTCP:LISTEN -iUDP -F...` | Listeners of own processes only (7 sockets / 3 processes here) | ~40 ms |
| `netstat -anv` | Lists sockets with `process:pid` column | ~3 ms |

**Open question:** this machine had no listeners owned by other users, so it is not yet confirmed whether `netstat -anv` shows (or attributes) other users' listeners without root. Re-test with a root-owned listener present (for example a Homebrew service started with `sudo brew services`).

**Quirk:** `netstat -an -p tcp` prints **nothing** when launched from a Go process (even through `/bin/sh`), while it works from a shell or Python. Not caused by environment variables or stdin. Plain `netstat -anv` (no `-p`) works from Go. Use `netstat -anv` and filter `tcp*`/`udp*` rows; never `-p`.

**Decision:** `lsof` is the primary listener source (owner attribution); `netstat -anv` is a cross-check to detect listeners `lsof` could not attribute.

## 5. Working directory via lsof

`lsof -n -d cwd -Fpn` across all processes: ~195 ms, own processes only. Slower than purego and no better coverage. Not used.

## 6. Not yet tested

- Docker Desktop and Colima port forwarder processes (no engine installed).
- Behavior on Intel Macs and older macOS versions.
- `netstat -anv` attribution of other users' listeners (see section 4).
