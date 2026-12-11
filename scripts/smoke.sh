#!/bin/sh
# End-to-end smoke test: build forge and run it the way a user does, directly
# from a shell. `go test` cannot cover this: macOS restricts the kernel socket
# table for processes launched by the unsigned go tool.
#
# Uses a throwaway FORGE_HOME; never touches your real config or database.
set -eu

ROOT=$(cd "$(dirname "$0")/.." && pwd)
WORK=$(mktemp -d)
LISTENER_PID=""
CONTAINER=""
# Preserve the script's exit status: the cleanup commands must not replace it.
cleanup() {
    status=$?
    set +e # cleanup failures (e.g. wait reporting the killed listener) must not change status
    if [ -n "$CONTAINER" ]; then docker rm -f "$CONTAINER" >/dev/null 2>&1; fi
    if [ -n "$LISTENER_PID" ]; then kill "$LISTENER_PID" 2>/dev/null; wait "$LISTENER_PID" 2>/dev/null; fi
    if [ -f "$WORK/shop/forge.yaml" ]; then "$WORK/forge" down -C "$WORK/shop" --yes >/dev/null 2>&1; fi
    rm -rf "$WORK"
    exit "$status"
}
trap cleanup EXIT
export FORGE_HOME="$WORK/home"

CGO_ENABLED=0 go build -o "$WORK/forge" "$ROOT/cmd/forge"
F="$WORK/forge"

fail() { echo "FAIL: $*" >&2; exit 1; }

# A listener we own, on a port chosen by the kernel.
python3 -I -c '
import socket, sys, time
s = socket.socket(); s.bind(("127.0.0.1", 0)); s.listen()
print(s.getsockname()[1], flush=True)
time.sleep(60)' > "$WORK/port" &
LISTENER_PID=$!
for _ in 1 2 3 4 5 6 7 8 9 10; do [ -s "$WORK/port" ] && break; sleep 0.2; done
PORT=$(cat "$WORK/port")
[ -n "$PORT" ] || fail "test listener did not start"

"$F" doctor >/dev/null || fail "doctor"

"$F" ports --udp --json > "$WORK/ports.json" || fail "ports exited non-zero"
python3 -I - "$WORK/ports.json" "$PORT" "$LISTENER_PID" <<'PY' || fail "ports output"
import json, sys
doc = json.load(open(sys.argv[1])); port, pid = int(sys.argv[2]), int(sys.argv[3])
ls = doc["data"]["listeners"]
mine = [l for l in ls if l["port"] == port and l["protocol"] == "tcp"]
assert mine, f"listener on {port} not found"
assert mine[0]["pid"] == pid, f"port {port} owner {mine[0]['pid']}, want {pid}"
assert mine[0]["source"] == "kernel", f"source {mine[0]['source']}: kernel table not used"
others = [l for l in ls if l.get("user") not in (None, "you")]
assert others, "no sockets owned by other users visible"
print(f"ok: port {port} -> pid {pid}; {len(ls)} listeners, {len(others)} owned by other users")
PY

"$F" inspect --json > "$WORK/inspect.json" || fail "inspect"
python3 -I -c '
import json, sys
d = json.load(open(sys.argv[1]))["data"]
assert d["host"]["cpu_count"] > 0 and d["process_count"] > 10 and d["top_cpu"]
print("ok: inspect", d["process_count"], "processes")' "$WORK/inspect.json" || fail "inspect output"

"$F" disk >/dev/null || fail "disk"

# health exits 3 when it finds problems on this machine; both are fine here.
set +e
"$F" health --json > "$WORK/health.json"; HEALTH=$?
set -e
[ "$HEALTH" -eq 0 ] || [ "$HEALTH" -eq 3 ] || fail "health exited $HEALTH"
python3 -I -c '
import json, sys
fs = json.load(open(sys.argv[1]))["data"]["findings"]
for f in fs:
    assert f["id"].startswith(f["rule_id"] + ":") and f["evidence"] and f["next_step"], f
print("ok: health", len(fs), "findings")' "$WORK/health.json" || fail "health output"

# A forge.yaml environment: up, status, diff, and down with real processes.
SHOP="$WORK/shop"
mkdir -p "$SHOP"
EPORT=$(python3 -I -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1])')
cat > "$SHOP/forge.yaml" <<EOF
services:
  prepare: {run: echo ran >> prepared, once: true}
  web:
    run: sh -c 'python3 -I -m http.server $EPORT --bind 127.0.0.1; true'
    url: http://127.0.0.1:$EPORT/
    port: $EPORT
    depends_on: [prepare]
EOF
"$F" up -C "$SHOP" </dev/null >/dev/null 2>&1 && fail "up ran without confirmation"
[ ! -e "$SHOP/prepared" ] || fail "up ran something before confirmation"
"$F" up -C "$SHOP" --yes > "$WORK/up.txt" 2>&1 || { cat "$WORK/up.txt"; fail "up"; }
"$F" status -C "$SHOP" >/dev/null || fail "status after up"
echo 20 > "$SHOP/.nvmrc"
"$F" diff -C "$SHOP" | grep -q '.nvmrc' || fail "diff did not show the new file"
"$F" down -C "$SHOP" --yes >/dev/null || fail "down"
python3 -I -c 'import socket,sys; s=socket.socket(); sys.exit(s.connect_ex(("127.0.0.1",int(sys.argv[1])))==0)' "$EPORT" || fail "server outlived down"
echo "ok: forge up, status, diff, down on port $EPORT"

# Docker checks run only when the docker CLI can reach an engine. They use a
# disposable, labeled container that is always removed.
if docker version >/dev/null 2>&1; then
    NAME="forge-smoke-$$"
    CONTAINER="$NAME"
    docker run -d --name "$NAME" --label forge.test=1 -p 127.0.0.1::80 \
        --health-cmd "wget -q -O /dev/null http://localhost/ || exit 1" --health-interval 1s nginx:alpine >/dev/null \
        || fail "could not start test container"
    for _ in 1 2 3 4 5 6 7 8 9 10; do
        [ "$(docker inspect -f '{{.State.Health.Status}}' "$NAME")" = healthy ] && break; sleep 1
    done
    HOSTPORT=$(docker port "$NAME" 80/tcp | head -1 | sed 's/.*://')
    "$F" docker --json > "$WORK/docker.json" || fail "docker exited non-zero"
    "$F" ports --json --port "$HOSTPORT" > "$WORK/dports.json" || fail "ports for container"
    python3 -I - "$WORK/docker.json" "$WORK/dports.json" "$NAME" "$HOSTPORT" <<'PY' || fail "docker output"
import json, sys
d = json.load(open(sys.argv[1]))["data"]["docker"]
ports = json.load(open(sys.argv[2]))["data"]["listeners"]
name, hostport = sys.argv[3], int(sys.argv[4])
c = [c for c in d["containers"] if c["name"] == name]
assert c, f"{name} not listed"
c = c[0]
assert c["state"] == "running" and c["health"] == "healthy", c
assert any(p["host_port"] == hostport and p["container_port"] == 80 for p in c["ports"]), c["ports"]
assert ports and ports[0]["pid"], f"no owner for host port {hostport}: {ports}"
print(f"ok: docker {d['engine']['kind']} {d['engine']['version']}; {name} healthy on {hostport}, held by {ports[0]['process_name']}")
PY
else
    echo "skip: docker engine not reachable from the docker CLI"
fi

echo "smoke: all checks passed"
