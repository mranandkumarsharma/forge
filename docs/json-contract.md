# JSON Contract (schema version 1)

Every `--json` output and every local API response uses the same envelope:

```json
{ "schema_version": 1, "command": "ports", "data": { ... } }
```

The CLI and the API build `data` with the same functions (`internal/report`), so
`forge ports --json` and `GET /api/v1/ports` return the same document shape.

## Compatibility rules

- **Additive changes stay at version 1:** new fields, new documents, new enum values
  in `kind`/`status`-style fields. Consumers must ignore unknown fields.
- **Breaking changes bump `schema_version`:** removing or renaming a field, changing
  a field's type or meaning.
- `null` means "not observed" (permission, unsupported, not measured). It is never
  used for zero or empty. Empty lists are `[]`.
- Times are RFC 3339 strings. Durations ending in `_ns` are nanoseconds; `_ms` are
  milliseconds. Sizes ending in `_bytes` are bytes.
- Finding IDs are stable: `<rule_id>:<6 hex>`.

## Documents

| Command / endpoint | `data` type (Go) | Notes |
|---|---|---|
| `inspect` | `report.Inspect` | `running_containers` is `null` when Docker is unavailable |
| `processes` (API only) | `report.Processes` | each row has `project` and `project_confidence` (`null` when unlinked) |
| `ports` | `report.Ports` | `container` is set on engine-forwarder listeners |
| `docker` | `report.Docker` | `docker` is `null` when the engine is unreachable |
| `disk` | `report.Disk` | |
| `projects` | `report.Projects` | each project lists linked processes with confidence and evidence |
| `health` | `report.Health` | findings sorted by severity |
| `explain` | `store.StoredFinding` | API: `/api/v1/findings/{id}` (full or short ID) |
| `history` | `store.History` | `largest_gap_ns` says how sparse the window is |
| `status` (CLI) | `app.StatusReport` | services of the project's `forge.yaml`; unrelated to the API's `status` |
| `check` | `projcheck.Report` | `level` is `ok`, `warn`, `fail`, or `info` (undecided) |
| `diff` | `app.DiffReport` | `not_compared` lists what was not observed both times |
| `diff-list` | `[]store.ProjectState` | `forge diff --list --json` |
| `doctor` | `app.DoctorReport` | CLI only: it may create the default config file |
| `status` (API only) | `api.Status` | |

Every document that comes from a collection includes `snapshot_id` (0 when a live
result was not saved) and `collectors`, one entry per collector with `status`
(`ok`, `partial`, `failed`), `fail_kind`, and `warnings`.

## Local API

`forge dashboard` serves `GET /api/v1/<endpoint>` on `127.0.0.1` only. Requests need the
per-run token in the `X-Forge-Token` header and a `Host` of `127.0.0.1:<port>` or
`localhost:<port>`. Only `GET` and `HEAD` are accepted. Live endpoints reuse a cached
collection for 2 seconds and save at most one snapshot every 5 minutes.
