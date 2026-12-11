#!/bin/sh
# Forge demo: the six scenarios from product_definition.md section 14, using
# disposable fixtures only (temp directories, local test servers, labeled
# test containers). Nothing outside a throwaway FORGE_HOME is changed, and
# everything started here is stopped on exit.
#
# Usage: scripts/demo.sh          (DEMO_PAUSE=1 waits for Enter between scenarios)
set -eu
ROOT=$(cd "$(dirname "$0")/.." && pwd)
WORK=$(mktemp -d)
export FORGE_HOME="$WORK/home"
PIDS=""
CONTAINERS=""
cleanup() {
    status=$?
    set +e
    for p in $PIDS; do kill "$p" 2>/dev/null; wait "$p" 2>/dev/null; done
    for c in $CONTAINERS; do docker rm -f "$c" >/dev/null 2>&1; done
    rm -rf "$WORK"
    exit "$status"
}
trap cleanup EXIT

say() { printf '\n\033[1m== %s\033[0m\n' "$*"; }
run() { printf '\033[2m$ forge %s\033[0m\n' "$*"; "$F" "$@" || true; }
pause() { [ "${DEMO_PAUSE:-0}" = 1 ] && { printf '\n[Enter] '; read -r _; } || true; }

# serve PORT DIR: a local HTTP server whose working directory is DIR.
serve() {
    (cd "$2" && exec python3 -I -m http.server "$1" --bind 127.0.0.1 >/dev/null 2>&1) &
    PIDS="$PIDS $!"
}

CGO_ENABLED=0 go build -o "$WORK/forge" "$ROOT/cmd/forge"
F="$WORK/forge"
CODE="$WORK/code"
mkdir -p "$CODE/shop-web" "$CODE/shop-api" "$WORK/cache"
touch "$CODE/shop-web/package.json" "$CODE/shop-api/go.mod"
mkdir -p "$FORGE_HOME"
cat > "$FORGE_HOME/config.yaml" <<EOF
projects:
  roots: [$CODE]
  max_depth: 2
monitored_dirs:
  - path: $WORK/cache
    growth_threshold: 20MiB
expectations:
  - {name: shop-web, port: 18601, project: $CODE/shop-web}
  - {name: shop-api, port: 18602}
  - {name: postgres, port: 18603, owner: postgres}
EOF

say "1. Port investigation: who owns this port, and which project is it?"
serve 18601 "$CODE/shop-web"
serve 18603 /tmp            # something that is not postgres holds the db port
sleep 1
run ports --port 18601
run projects --active
pause

say "2. Container health: an unhealthy container, explained"
if docker version >/dev/null 2>&1; then
    NAME="forge-demo-$$"
    docker run -d --name "$NAME" --label forge.test=1 \
        --label com.docker.compose.project.working_dir="$CODE/shop-api" \
        --health-cmd "exit 1" --health-interval 1s --health-retries 1 nginx:alpine >/dev/null
    CONTAINERS="$NAME"
    sleep 4
    run health
    ID=$("$F" health --json | python3 -I -c 'import json,sys; print(next(f["id"] for f in json.load(sys.stdin)["data"]["findings"] if f["rule_id"] == "container.unhealthy"))')
    run explain "$ID"
else
    echo "(skipped: no Docker engine reachable from the docker CLI)"
    run health
fi
pause

say "3. Resource growth: a monitored directory grows between snapshots"
run disk
head -c $((40 * 1024 * 1024)) /dev/zero > "$WORK/cache/blob"   # 40 MiB of test data
sync
run health
pause

say "4. Partial failure: Docker unavailable, everything else still works"
DOCKER_HOST="unix://$WORK/no-such.sock" "$F" inspect | sed -n '1,3p;/Limitations/,$p'
pause

say "5. Permission limitations: what Forge cannot see without root"
run doctor
printf '\n(Under go run, or when launched by another unsigned program, the socket table\n is restricted too; doctor reports that as a [warn] sockets line.)\n'
pause

say "6. Recovery: kill Forge mid-collection, then check the database"
for i in 1 2 3 4 5; do
    "$F" inspect --json >/dev/null 2>&1 &
    p=$!
    sleep "0.$((i * 15))"
    kill -9 "$p" 2>/dev/null || true
    wait "$p" 2>/dev/null || true
done
run doctor
run history --since 1h

say "Demo complete. Test servers and containers are being removed."
