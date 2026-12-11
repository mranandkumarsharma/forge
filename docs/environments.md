# Project environments

`forge.yaml`, at the root of a repository, says what the project runs. Commit it:
teammates then start the project with one command.

```yaml
version: 1
name: shop

requires:
  tools: {node: ">=20", python: "3.12"}   # node, python, go, ruby, java
  env: [DATABASE_URL]                     # names only; each must have a value

services:
  db:
    compose: postgres            # a service in this project's Compose file
    port: 5432
  migrate:
    run: npm run migrate
    once: true                   # finishes, instead of staying up
    depends_on: [db]
  api:
    run: npm run dev
    dir: api                     # relative to forge.yaml
    port: 3000
    url: http://localhost:3000/health
    depends_on: [migrate]
    ready_timeout: 90s           # default 60s; 5m for once and compose
```

Each service has exactly one of `run` (a shell command on one line) or `compose`.
Unknown keys are errors, so a typo cannot silently change what starts.

## Starting and stopping

`forge up` starts what is not running, dependencies first, and waits for each service:
for `url` to answer 2xx or 3xx, else for `port` to accept connections. If one fails,
services that depend on it are skipped. `forge up api` starts only `api` and what it needs.

- The plan is always printed first, and nothing runs until you confirm. `--yes` skips the
  question, `--dry-run` stops after the plan. Without a terminal, `--yes` is required.
- If something else holds a port, `forge up` says what it is and stops there.
  `--free-ports` adds stopping it to the plan.
- A `once` command runs when something that depends on it has to start, so running `forge up`
  again does not repeat migrations.

`forge down` stops the services, dependents first. It stops only what belongs to this project:
process groups Forge started, processes running from the project's folder on a declared port, and
its Compose containers. `forge status` exits with 3 unless everything is running.

In `forge top`, use `u` and `d` on the Projects tab.

## What stops this project from running?

`forge check` works with or without `forge.yaml`. It compares the versions asked for by `.nvmrc`,
`.node-version`, `.python-version`, `.ruby-version`, `.java-version`, `.tool-versions`,
`package.json`, `go.mod`, and `pyproject.toml` with what is installed. It also checks packages,
the variables named in `.env.example`, Docker, and ports. It never runs project code.

`forge check --fix` offers to install packages and to create `.env` from its example, after a preview.

## What changed since it last worked?

When every service starts, `forge up` saves the project's state. `forge mark --note "login works"`
saves it whenever you like. `forge diff` then shows what is different now: tool versions, container
images (including a rebuilt image with the same tag), port owners, services, lockfiles and other
configuration files, variable names, and the Git branch and commit.

If nothing changed since the newest state, it compares with the last one that differs. `--list` shows
the saved states (the newest 20 per project) and `--state ID` picks one.

States hold versions, file hashes, and variable names. They never hold values or file contents.
