# Forge

Local, read-only observability for your macOS developer environment: what is
running, which project owns it, what is using your resources, and why a local
service is unhealthy.

Status: week 2 (developer environment discovery). See `product_definition.md`, `architecture.md`,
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
| `forge projects [--json]` | done |
| `forge health`, `explain` | week 3 |
| `forge history` | week 4 |
| `forge top` (live terminal dashboard) | week 5 |
| `forge dashboard` (local web dashboard) | week 5 |

Exit codes: `0` success, `1` failure, `2` usage error.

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
