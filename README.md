# Forge

Local, read-only observability for your macOS developer environment: what is
running, which project owns it, what is using your resources, and why a local
service is unhealthy.

Status: week 4 (history and local API). JSON format: `docs/json-contract.md`. See `product_definition.md`, `architecture.md`,
and `docs/platform-notes.md`.

## Build

Requires Go 1.27+. No cgo, no Xcode tools.

```bash
CGO_ENABLED=0 go build -o forge ./cmd/forge
./forge doctor
```

`forge doctor` creates `~/.config/forge/config.yaml` (defaults) and
`~/Library/Application Support/Forge/forge.db` if absent. Set `FORGE_HOME` to
put both somewhere else, for example for tests or demos.

## Commands

| Command | Status |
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
| `forge history [--since 24h\|7d] [--json]` | done |
| `forge top [--interval 2s]` | done (q quits, tab/1-6 switch, / filter, s sort) |
| `forge dashboard [--port N] [--no-open]` | API done; web frontend week 5 |

Exit codes: `0` success, `1` failure, `2` usage error, `3` `forge health` found warnings or errors.

## Development

```bash
gofmt -l .
go vet ./...
go test -race ./...
./scripts/smoke.sh   # end-to-end, runs the real binary from a shell;
                     # includes Docker checks when the docker CLI reaches an engine
```

Run the built binary directly from a terminal. Under `go run`, macOS hides
other processes' sockets from Forge (see `docs/platform-notes.md` section 4a);
`forge doctor` warns when this happens.
