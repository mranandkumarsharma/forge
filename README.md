# Forge

Local, read-only observability for your macOS developer environment: what is
running, which project owns it, what is using your resources, and why a local
service is unhealthy.

Status: Phase 0 (foundation). See `product_definition.md`, `architecture.md`,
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
| `forge doctor [--json]` | done (platform, config, database) |
| `forge inspect`, `ports`, `disk` | week 1 |
| `forge docker`, `projects` | week 2 |
| `forge health`, `explain` | week 3 |
| `forge history` | week 4 |

Exit codes: `0` success, `1` failure, `2` usage error.

## Development

```bash
gofmt -l .
go vet ./...
go test -race ./...
```
