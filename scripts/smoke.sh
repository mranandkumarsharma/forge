#!/bin/sh
# End-to-end smoke test: build forge and run it the way a user does, directly
# from a shell. `go test` cannot cover this: macOS restricts the kernel socket
# table for processes launched by the unsigned go tool.
#
# Uses a throwaway FORGE_HOME; never touches your real config or database.
set -eu

ROOT=$(cd "$(dirname "$0")/.." && pwd)
WORK=$(mktemp -d)
trap 'kill "$LISTENER_PID" 2>/dev/null && wait "$LISTENER_PID" 2>/dev/null; rm -rf "$WORK"' EXIT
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
echo "smoke: all checks passed"
