#!/bin/sh
# Failure scenarios against the real binary, with a throwaway FORGE_HOME:
#   1. SIGKILL during collection and saving, repeatedly: database stays intact.
#   2. Concurrent commands on one database: all succeed.
#   3. Docker engine absent: other collectors still work.
#   4. Corrupt config and corrupt database: clear errors, files untouched.
set -eu
ROOT=$(cd "$(dirname "$0")/.." && pwd)
WORK=$(mktemp -d)
trap 'rm -rf "$WORK"' EXIT
export FORGE_HOME="$WORK/home"
CGO_ENABLED=0 go build -o "$WORK/forge" "$ROOT/cmd/forge"
F="$WORK/forge"
DB="$FORGE_HOME/data/forge.db"
fail() { echo "FAIL: $*" >&2; exit 1; }
"$F" doctor >/dev/null

check_db() {
    python3 -I - "$DB" <<'PY'
import sqlite3, sys
db = sqlite3.connect(sys.argv[1])
ok = db.execute("PRAGMA integrity_check").fetchone()[0]
incomplete = db.execute("SELECT COUNT(*) FROM snapshots WHERE complete = 0").fetchone()[0]
orphans = db.execute("SELECT COUNT(*) FROM process_snapshots p LEFT JOIN snapshots s ON s.id = p.snapshot_id WHERE s.id IS NULL").fetchone()[0]
total = db.execute("SELECT COUNT(*) FROM snapshots").fetchone()[0]
print(f"integrity={ok} snapshots={total} incomplete={incomplete} orphan_rows={orphans}")
sys.exit(0 if ok == "ok" and incomplete == 0 and orphans == 0 else 1)
PY
}

echo "1. SIGKILL during collection, 25 times at varying points"
for i in $(seq 25); do
    "$F" inspect --json >/dev/null 2>&1 &
    pid=$!
    sleep "0.$(( (i * 37) % 9 + 1 ))"
    kill -9 "$pid" 2>/dev/null || true
    wait "$pid" 2>/dev/null || true
done
check_db || fail "database damaged after SIGKILL"
"$F" doctor | grep -q "integrity ok" || fail "doctor does not report integrity ok"

echo "2. six commands at once on one database"
# Expected exits: health returns 3 when it has findings; docker returns 1
# when no engine is reachable (as on CI runners), which it reports cleanly.
if docker version >/dev/null 2>&1; then docker_ok=0; else docker_ok=1; fi
for cmd in inspect ports health projects disk docker; do
    ( set +e; "$F" "$cmd" --json > "$WORK/$cmd.json" 2> "$WORK/$cmd.err"; echo $? > "$WORK/$cmd.code" ) &
done
wait
bad=""
for cmd in inspect ports health projects disk docker; do
    code=$(cat "$WORK/$cmd.code")
    case "$cmd:$code" in
        *:0 | health:3) ;;
        docker:1) [ "$docker_ok" -eq 1 ] || bad="$bad $cmd(exit 1)" ;;
        *) bad="$bad $cmd(exit $code)" ;;
    esac
done
[ -z "$bad" ] || { for c in $bad; do n=${c%%(*}; echo "--- $n stderr:"; cat "$WORK/$n.err"; done; fail "concurrent commands failed:$bad"; }
grep -l "snapshot not saved\|locked" "$WORK"/*.err && fail "a concurrent save failed"
check_db || fail "database damaged after concurrent writes"

echo "3. Docker engine absent"
DOCKER_HOST="unix://$WORK/no-such.sock" "$F" inspect --json > "$WORK/nodocker.json" || fail "inspect failed without Docker"
python3 -I -c '
import json, sys
d = json.load(open(sys.argv[1]))["data"]
runs = {r["collector"]: r for r in d["collectors"]}
assert runs["docker"]["status"] == "failed" and runs["docker"]["fail_kind"] == "unavailable", runs["docker"]
assert runs["processes"]["status"] != "failed" and runs["ports"]["status"] != "failed"
assert d["running_containers"] is None and d["process_count"] > 10
print("   docker failed as unavailable; processes, ports, host still collected")' "$WORK/nodocker.json" || fail "partial failure not handled"
set +e
DOCKER_HOST="unix://$WORK/no-such.sock" "$F" docker > "$WORK/docker.txt" 2>&1; s=$?
set -e
[ "$s" -eq 1 ] && grep -q "not available" "$WORK/docker.txt" || fail "forge docker without engine: exit $s"

echo "4. corrupt config and corrupt database"
cp "$FORGE_HOME/config.yaml" "$WORK/config.bak"
printf 'expectations: [this is: not valid\n' > "$FORGE_HOME/config.yaml"
set +e; "$F" ports > /dev/null 2> "$WORK/cfg.err"; s=$?; set -e
[ "$s" -eq 1 ] && grep -q "parsing" "$WORK/cfg.err" || fail "corrupt config: exit $s"
cp "$WORK/config.bak" "$FORGE_HOME/config.yaml"
rm -f "$DB-wal" "$DB-shm"
head -c 16384 /dev/urandom > "$DB"
sum=$(shasum "$DB")
set +e; "$F" ports > /dev/null 2> "$WORK/db.err"; s=$?; set -e
[ "$s" -eq 1 ] && grep -qi "database" "$WORK/db.err" || fail "corrupt database: exit $s"
[ "$(shasum "$DB")" = "$sum" ] || fail "corrupt database was modified"
"$F" doctor > "$WORK/doctor.txt" 2>&1 && fail "doctor passed with a corrupt database"
grep -q "\[fail\] database" "$WORK/doctor.txt" || fail "doctor did not flag the database"
echo "   clear errors; files left untouched for inspection"
echo "failure: all scenarios passed"
