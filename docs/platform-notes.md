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

| Source | Coverage without root | Cost |
|---|---|---|
| Kernel socket table: `sysctl net.inet.{tcp,udp}.pcblist_n` | **All users' sockets with owning PID** (e.g. root's `syslogd`, `_mdnsresponder`), when not restricted (section 4a) | ~1 ms |
| `lsof -nP -iTCP -sTCP:LISTEN -iUDP -F...` | Current user's sockets only | ~40 ms |
| `netstat -anv` | All users' sockets with `process:pid`, **but only when not launched by an unsigned program** (section 4a); process names truncated | ~3 ms |

**Decision:** decode the kernel socket table directly. lsof is the fallback. netstat is not used.

The `pcblist_n` records (`xinpcb_n`, `xsocket_n`, `xtcpcb_n`) are **private** XNU structs, absent from the public SDK, declared under `#pragma pack(4)`. Offsets come from the XNU sources and were confirmed on this machine against lsof (identical PIDs and ports for every TCP listener lsof can see) and known values (uid 0 for `syslogd`, `INP_IPV4`/`INP_IPV6` flags). Record lengths observed: inpcb 104, socket 104, rcvbuf/sndbuf 32, stats 136, tcpcb 204, header/trailer 24.

**Guard:** every record's length must equal the expected size for its kind, and unknown kinds are rejected. On any mismatch Forge discards the kernel data and falls back to lsof with a warning. A future macOS that changes the layout degrades to "your sockets only" and never produces wrong owners.

## 4a. Socket visibility depends on how Forge was launched

Measured, not explained by Apple documentation:

| Launch chain | Kernel sockets visible |
|---|---|
| shell → `forge` (ad-hoc signed) | all (47 of 47) |
| shell → ad-hoc binary → `forge`, incl. `go run`, `go test` | **only the process's own** (0 of 49) |
| shell → ad-hoc binary → `python3` → `netstat` | none |
| shell → ad-hoc C program that `exec`s netstat (no fork) | all |

A process started by an unsigned (ad-hoc signed) program sees only its own sockets, and the restriction is inherited by its descendants. The Homebrew `go` tool is ad-hoc signed, so `go run` and `go test` are always restricted. This happens with or without this session's command sandbox. It also explains the earlier "`netstat -p tcp` prints nothing from Go" quirk: it was never about `-p`.

**Detection:** the table header still reports the true socket count. If fewer than half the reported sockets come back, Forge reports `ErrRestricted`, falls back to lsof, and `forge doctor` shows a `sockets` warning.

**Testing consequence:** `go test` cannot exercise the unrestricted path. `scripts/smoke.sh` builds forge and runs it directly from a shell to cover it.

**Open:** whether a Developer ID signed and notarized forge launched by another program is restricted. No signing identity was available on this machine.

## 5. Working directory via lsof

`lsof -n -d cwd -Fpn` across all processes: ~195 ms, own processes only. Slower than purego and no better coverage. Not used.

## 6. Memory and host CPU

- Total memory: `hw.memsize`. Available memory: `kern.memorystatus_level` (the kernel's percentage of memory available) times total. Pressure: `vm.memory_pressure`. There is no sysctl for inactive pages, so a page-count estimate would need `host_statistics64`. The kernel's own figure is preferred.
- Host CPU %: **not** from `host_statistics(HOST_CPU_LOAD_INFO)`. Those tick counters are updated in bursts about once per second (observed: +1,371 ticks after 982 ms, then no change for several 20 ms polls), so a 500 ms sample often reads zero change. Host CPU is instead the sum of per-process CPU over the sampling interval divided by the logical CPU count. This excludes the kernel and processes that exit during sampling, so it slightly understates utilization.
- Per-process CPU time from `proc_pidinfo` is in mach time units (ticks on Apple silicon) and is converted with `mach_timebase_info`. A test checks that 100 ms of busy-looping registers as roughly 100 ms.

## 7. Volumes

`/` is the sealed, read-only system volume. User data lives on `/System/Volumes/Data`, which is marked `nobrowse`. Forge always shows both, plus any browsable non-pseudo filesystem, and hides other `nobrowse` system volumes (VM, Preboot, Update, …). APFS volumes in one container share free space.

## 8. Docker contexts

- The active endpoint is resolved like the docker CLI does: `DOCKER_HOST`, then `DOCKER_CONTEXT`, then `currentContext` in `~/.docker/config.json` (or `$DOCKER_CONFIG`), then `unix:///var/run/docker.sock`. Named context metadata is read from `contexts/meta/<sha256(name)>/meta.json`. Forge never changes the active context.
- Forge uses the Engine API directly over the unix socket, GET only, no Docker SDK. `tcp://` and `ssh://` endpoints are reported as unsupported.
- Container health needs one inspect call per running container (at most 4 in parallel). The inspect response contains environment variables; Forge does not decode them.
- Image sizes include shared layers, so their sum overstates disk use. Volume sizes are not measured (`/system/df` is expensive).
- **Colima 0.10.3 (Virtualization.Framework, virtiofs), Docker engine 29.5.2, API 1.54. Confirmed live:**
  - Socket: `~/.colima/default/docker.sock`.
  - On this machine Colima did **not** create a `colima` Docker context; the active context stayed `default` (`/var/run/docker.sock`, which does not exist). Forge reports the engine as unavailable (it never switches contexts) and adds a hint naming the existing Colima socket and the command to create and use a context.
  - Published ports are held on the host by an **`ssh`** process (Colima's port-forwarding tunnel), listening on IPv4 `*`. Because users also run `ssh -L` tunnels, a listener owned by `ssh` may only be attributed to a container when its port matches one of the container's published host ports (week 3 correlation rule).
  - Health from inspect (`healthy`), exited state, and IPv4/IPv6 bindings of the same port all decode correctly.
- Docker Desktop is untested; its forwarder names (`com.docker.backend`, `vpnkit-bridge`) come from documentation.

## 9. Project discovery

- `__MACOSX` folders (from macOS zip archives) mirror the archived tree with AppleDouble files, including fake `.git` directories. They are always skipped.

## 10. Not yet tested

- Docker Desktop and Colima port forwarder processes (no engine installed).
- Behavior on Intel Macs and older macOS versions.
