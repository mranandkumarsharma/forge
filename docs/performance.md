# Performance (measured)

Machine: Apple silicon, 14 logical CPUs, 36 GiB RAM, macOS 27.2.1; ~1,000
processes; 48 projects under the default roots; Colima running. Date:
2026-12-11. Reproduce with `make bench` and `scripts/bench-dashboard.sh`.

## Targets (product_definition.md section 10)

| Target | Result | Status |
|---|---|---|
| `forge inspect` under 3 s | p50 0.57 s, p90 0.58 s (10 runs); 0.5 s of it is the deliberate CPU sampling interval | Met |
| Core memory below 100 MB | Peak 25.5 MiB (CLI), 30.1 MiB (dashboard over 10 minutes) | Met |
| Background collection below 1% average CPU over 10 minutes | Background collection (P2) is not built. Closest measurement: an open dashboard polled every 2 s used **1.93% of one core = 0.14% of total CPU** before optimization (10-minute run) and **1.41% of one core = 0.10% of total CPU** after (3-minute run); idle dashboard 0.000% | See note |

Note on the CPU target: an open dashboard refreshing every 2 seconds is far
busier than the planned background collection, which will run every few
minutes. Measured against total CPU it is well under 1%; against one core it
is about 1.4% while a dashboard is actively polling, and zero when nothing
is polling. Most of the remaining cost is sampling ~1,000 processes twice per
refresh (libproc plus one `ps` call for other users' processes).

## CLI commands

Warm filesystem cache, 10 runs each, `scripts/bench-cli.sh`:

| Command | p50 | p90 | Peak memory |
|---|---|---|---|
| inspect | 0.57 s | 0.58 s | 25.5 MiB |
| ports | 0.03 s | 0.04 s | 24.9 MiB |
| docker | 0.03 s | 0.03 s | 17.6 MiB |
| projects | 0.04 s | 0.04 s | 25.2 MiB |
| disk | < 0.01 s | < 0.01 s | 16.6 MiB |
| health | 0.04 s | 0.04 s | 25.1 MiB |

A cold first run of `projects` over `~/Documents` took 0.55 s.

## Scaling (Go benchmarks)

| Path | Input | Before | After |
|---|---|---|---|
| Correlation | 5,000 processes, 300 projects, 500 listeners, 100 containers | 84.1 ms | 4.9 ms (ancestor lookup in a set instead of scanning every root) |
| Project discovery | ~20,000 directories, 400 projects | 602 ms, 93 MB allocated | 375 ms, 34 MB (one directory read per folder instead of six `lstat`s) |
| Socket table decoding | 10,000 TCP sockets | 0.59 ms (10 GB/s) | unchanged |
| Saving a snapshot | 1,000 processes | 2.3 ms | unchanged |

Live views additionally reuse directory sizes and the project list between
saved snapshots instead of walking the filesystem on every refresh.

## Database growth

| Snapshot | Size |
|---|---|
| `health` on this machine | ~22 KiB (was ~185 KiB when every process was stored) |

Snapshots keep only the processes history uses: port owners, processes
linked to a project, and the top 25 by CPU and by memory. The total count is
stored separately for the process chart. With the background agent or a
dashboard saving every 5 minutes, growth is about 6 MiB per day, so the
default 14 days fit well inside the default 200 MiB cap.
