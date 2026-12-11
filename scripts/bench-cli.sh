#!/bin/sh
# Measures wall time and peak memory of each CLI command over RUNS runs.
# Uses a throwaway FORGE_HOME. Usage: scripts/bench-cli.sh [RUNS=10]
set -eu
RUNS=${1:-10}
ROOT=$(cd "$(dirname "$0")/.." && pwd)
WORK=$(mktemp -d)
trap 'rm -rf "$WORK"' EXIT
export FORGE_HOME="$WORK/home"
CGO_ENABLED=0 go build -o "$WORK/forge" "$ROOT/cmd/forge"
"$WORK/forge" doctor >/dev/null

printf "%-10s %8s %8s %8s %10s\n" command p50_s p90_s max_s peak_MiB
for cmd in inspect ports docker projects disk health; do
    : > "$WORK/times"
    for _ in $(seq "$RUNS"); do
        set +e
        /usr/bin/time -l "$WORK/forge" "$cmd" --json > /dev/null 2> "$WORK/t"
        set -e
        awk '/real/ {r=$1} /maximum resident set size/ {m=$1} END {print r, m}' "$WORK/t" >> "$WORK/times"
    done
    sort -n "$WORK/times" | awk -v cmd="$cmd" '{r[NR]=$1; if ($2 > m) m = $2} END {
        p50 = r[int((NR + 1) / 2)]; p90 = r[int(NR * 0.9 + 0.5)]; if (p90 == "") p90 = r[NR]
        printf "%-10s %8.2f %8.2f %8.2f %10.1f\n", cmd, p50, p90, r[NR], m / 1048576 }'
done
