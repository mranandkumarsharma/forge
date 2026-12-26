# Forge

[![CI](https://github.com/mranandkumarsharma/forge/actions/workflows/ci.yml/badge.svg)](https://github.com/mranandkumarsharma/forge/actions/workflows/ci.yml)

**What is running on this Mac, which project does it belong to, and why does
my local service not work?** Forge answers that in the terminal, in a web
dashboard, and in the menu bar. It runs only on your Mac, needs no account,
and sends nothing anywhere.

![The Forge dashboard with two sample projects: one is running, the other should listen on port 8000 but does not](docs/dashboard.png)

*Made-up sample projects.* The same in the terminal:

```console
$ forge ports --port 5173
  PROTO  ADDRESS    PORT  PID    PROCESS  USER
  tcp    127.0.0.1  5173  45553  Python   you

$ forge health
0 error(s), 1 warning(s), 0 note(s)

WARNING shop-api is not listening on port 8000
        id: expectation.not-listening:876767   confidence: high
        next: Start shop-api, or check its logs for why it exited. Verify with: forge ports --port 8000
```

- **Looks first, changes only when you confirm.** Stopping a process, freeing a port, or cleaning up
  shows the exact steps before anything happens. Forge checks each target again just before acting,
  and refuses other users' processes. Folders go to the Trash.
- **Says what it does not know.** If a check could not run, the result says so.

## Try it in one minute

You need a Mac, Go 1.27+, and Node.js 20+ (only to build the dashboard).

```bash
git clone https://github.com/mranandkumarsharma/forge.git && cd forge
make
./forge dashboard
```

Forge looks for projects in `~/code`, `~/src`, `~/dev`, `~/Projects`, and
`~/Documents`. If yours are elsewhere, change `projects.roots` in
`~/.config/forge/config.yaml`, which the first start creates. History is kept
in `~/Library/Application Support/Forge/`. To put both somewhere else for a
trial, run `export FORGE_HOME=/tmp/forge-try` first.

Without Node, `CGO_ENABLED=0 go build ./cmd/forge` builds everything except the web page.

## Limits

- **macOS only**, tested on Apple silicon with macOS 27.2. Intel Macs and Docker Desktop are untested;
  Docker is tested with Colima.
- Without root, macOS hides the folders of other users' processes. Forge does not ask for root.
- Logs exist only for programs Forge started, and for containers.
- Compose services in `forge.yaml` were tested only with a stand-in for Docker, not a real engine.
- The menu bar app is not signed, so macOS may ask before opening it.

The full list is in [docs/limitations.md](docs/limitations.md).

## Using the dashboard

- **Projects** (home): your repos as cards — servers with clickable ports, containers, git branch and
  uncommitted changes. Open a project in your editor, Finder, or Terminal; stop a server, a container,
  or the whole project.
- **Forge suggests watching**: services found in `docker-compose.yml`, `package.json`, `.env`, and
  `Procfile`. Click **Watch** and Forge flags them when they stop or another process takes the port.
- **Processes / Ports / Containers**: stop or force-stop your processes, free a port, start/stop/restart
  containers.
- **Cleanup**: scan for reclaimable space (node_modules, language caches, unused Docker data), pick
  items, confirm. Folders go to the Trash.
- **Activity**: every action Forge has taken.

### Project environments

```bash
cd ~/code/shop
forge check          # what stops this project from running here?
forge init --write   # draft forge.yaml from the project's files, then edit it
forge up             # start everything in order, waiting until each service is ready
forge status         # what runs, what does not, what is on the wrong port
forge diff           # what changed since it last worked?
forge down
```

See [docs/environments.md](docs/environments.md) for the `forge.yaml` format.

### Menu bar

```bash
make menubar-install   # builds ForgeBar and copies it to ~/Applications
```

A hammer in the menu bar shows the number of open problems (from the background agent), lists them,
and opens the dashboard. To start it at login, add ForgeBar in System Settings > General > Login Items.

### Notifications

```bash
make install                  # builds and installs ~/bin/forge (safe for a running agent)
~/bin/forge agent install     # checks every minute, notifies new and resolved problems
~/bin/forge agent test        # send a test notification
~/bin/forge agent status
~/bin/forge agent uninstall
```

## Commands

| Command | Notes |
|---|---|
| `forge version` | done |
| `forge doctor [--json]` | done (platform, config, database, socket visibility) |
| `forge inspect [--top N] [--json]` | done |
| `forge ports [--udp] [--port N] [--json]` | done |
| `forge disk [--json]` | done |
| `forge docker [--running] [--json]` | done (tested on Colima; Docker Desktop untested) |
| `forge projects [--active] [--json]` | done (shows linked processes, ports, containers) |
| `forge health [--json]` | done |
| `forge explain <id> [--json]` | done (accepts the short ID after the colon) |
| `forge check [--fix] [--json]` | done (tool versions, packages, env names, Docker, ports; `--fix` after a preview) |
| `forge init [--write]` | done |
| `forge up [service...] [--free-ports] [--dry-run] [--yes]` | done (Compose services not yet tested against a real engine) |
| `forge down [service...] [--dry-run] [--yes]` | done |
| `forge status [--json]` | done (exit 3 unless everything is running) |
| `forge mark [--note TEXT]`, `forge diff [--list] [--state ID] [--json]` | done |
| `forge history [--since 24h\|7d] [--json]` | done |
| `forge top [--interval 2s] [--read-only]` | done (tab/1-6 switch, / filter, s sort; actions: x stop, X force stop, x free port, R/S restart/start container, S start project, u/d forge.yaml up/down, e/f/t open project; y confirms; L logs of started processes and containers, also with --read-only) |
| `forge dashboard [--port N] [--no-open]` | done (projects home, actions with confirmation, cleanup, activity, history charts) |
| `forge agent install\|uninstall\|status\|test` | done (background notifications) |

Exit codes: `0` success, `1` failure, `2` usage error, `3` `forge health` or `forge check` found problems, or `forge status` found something not running.

## Development

```bash
make check           # gofmt, go vet, go test -race, web typecheck + lint + tests
make smoke           # end-to-end: runs the real binary from a shell;
                     # includes Docker checks when the docker CLI reaches an engine
make failure         # SIGKILL mid-save, concurrent commands, Docker absent, corrupt files
make demo            # the six product demo scenarios with disposable fixtures
make bench           # Go benchmarks and CLI latency/memory (see docs/performance.md)
```

Frontend development: run `./forge dashboard --port 7777 --no-open`, then `cd web && npm run dev`
and open the Vite URL with the printed `#token=…` appended. Vite proxies `/api` to Forge.

More: [architecture](architecture.md), [JSON output](docs/json-contract.md),
[performance](docs/performance.md), [platform notes](docs/platform-notes.md),
[product definition](product_definition.md).

Run the built binary directly from a terminal. Under `go run`, macOS hides
other processes' sockets from Forge (see `docs/platform-notes.md` section 4a);
`forge doctor` warns when this happens.
