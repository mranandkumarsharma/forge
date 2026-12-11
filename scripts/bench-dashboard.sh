#!/bin/sh
# Measures the CPU and memory cost of an open web dashboard: polls
# /api/v1/inspect every 2 s (what the Overview tab does) for DURATION
# seconds, then idles for IDLE seconds. Uses a throwaway FORGE_HOME.
#
# Usage: scripts/bench-dashboard.sh [DURATION=600] [IDLE=120]
set -eu
DURATION=${1:-600}
IDLE=${2:-120}
ROOT=$(cd "$(dirname "$0")/.." && pwd)
WORK=$(mktemp -d)
export FORGE_HOME="$WORK/home"
FORGE_PID=""
cleanup() {
    status=$?
    set +e
    if [ -n "$FORGE_PID" ]; then kill -INT "$FORGE_PID" 2>/dev/null; wait "$FORGE_PID" 2>/dev/null; fi
    rm -rf "$WORK"
    exit "$status"
}
trap cleanup EXIT

CGO_ENABLED=0 go build -o "$WORK/forge" "$ROOT/cmd/forge"
"$WORK/forge" dashboard --port 0 --no-open > "$WORK/out" 2>&1 &
FORGE_PID=$!
for _ in 1 2 3 4 5 6 7 8 9 10; do grep -q token= "$WORK/out" 2>/dev/null && break; sleep 0.3; done
URL=$(grep -o 'http://[^ ]*' "$WORK/out"); BASE=${URL%%/#*}; TOK=${URL##*token=}

# cpu_seconds converts ps's cumulative CPU time ([[dd-]hh:]mm:ss.cc) to seconds.
cpu_seconds() {
    ps -o time= -p "$FORGE_PID" | awk '{
        n = split($1, d, "-"); days = (n == 2) ? d[1] : 0; t = d[n];
        k = split(t, p, ":"); s = 0; for (i = 1; i <= k; i++) s = s * 60 + p[i];
        print s + days * 86400 }'
}
rss_kib() { ps -o rss= -p "$FORGE_PID" | tr -d ' '; }

curl -s -o /dev/null -H "X-Forge-Token: $TOK" "$BASE/api/v1/inspect"   # warm up
c0=$(cpu_seconds); t0=$(date +%s); peak=0; n=0; slow=0
while [ $(( $(date +%s) - t0 )) -lt "$DURATION" ]; do
    ms=$(curl -s -o /dev/null -w '%{time_total}' -H "X-Forge-Token: $TOK" "$BASE/api/v1/inspect" | awk '{printf "%d", $1 * 1000}')
    n=$((n + 1)); [ "$ms" -gt 3000 ] && slow=$((slow + 1))
    r=$(rss_kib); [ "$r" -gt "$peak" ] && peak=$r
    sleep 2
done
c1=$(cpu_seconds); t1=$(date +%s)
sleep "$IDLE"
c2=$(cpu_seconds); t2=$(date +%s)
cores=$(sysctl -n hw.logicalcpu)

awk -v c0="$c0" -v c1="$c1" -v c2="$c2" -v t0="$t0" -v t1="$t1" -v t2="$t2" -v peak="$peak" -v n="$n" -v slow="$slow" -v cores="$cores" -v rss="$(rss_kib)" 'BEGIN {
    act = (c1 - c0) / (t1 - t0) * 100; idle = (c2 - c1) / (t2 - t1) * 100
    printf "active polling: %d requests over %ds, %d slower than 3s\n", n, t1 - t0, slow
    printf "  forge CPU: %.2f%% of one core (%.3f%% of all %d cores)\n", act, act / cores, cores
    printf "  peak RSS: %.1f MiB\n", peak / 1024
    printf "idle (no requests) for %ds\n", t2 - t1
    printf "  forge CPU: %.3f%% of one core; RSS %.1f MiB\n", idle, rss / 1024
}'
"$WORK/forge" doctor | grep -A2 database | sed -n 1,3p
