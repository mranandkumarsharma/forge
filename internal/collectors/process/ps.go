package process

import (
	"bufio"
	"bytes"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// psUsage is resource usage read from /bin/ps for one process.
type psUsage struct {
	RSSBytes  uint64
	CPUTimeNs uint64
}

// psArgs requests only numeric columns: never command lines.
var psArgs = []string{"-axo", "pid=,rss=,time="}

// parsePS parses `ps -axo pid=,rss=,time=` output. Malformed lines are
// counted and skipped rather than failing the whole parse.
func parsePS(out []byte) (rows map[int]psUsage, malformed int) {
	rows = make(map[int]psUsage)
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) == 0 {
			continue
		}
		if len(f) != 3 {
			malformed++
			continue
		}
		pid, err1 := strconv.Atoi(f[0])
		rssKiB, err2 := strconv.ParseUint(f[1], 10, 64)
		cpu, err3 := parseCPUTime(f[2])
		if err1 != nil || err2 != nil || err3 != nil {
			malformed++
			continue
		}
		rows[pid] = psUsage{RSSBytes: rssKiB * 1024, CPUTimeNs: uint64(cpu)}
	}
	return rows, malformed
}

// parseCPUTime parses ps's cumulative CPU time: "[DD-][HH:]MM:SS[.cc]".
// macOS lets minutes exceed 59, e.g. "613:49.00".
func parseCPUTime(s string) (time.Duration, error) {
	var days int
	if d, rest, ok := strings.Cut(s, "-"); ok {
		n, err := strconv.Atoi(d)
		if err != nil || n < 0 {
			return 0, fmt.Errorf("bad days in %q", s)
		}
		days, s = n, rest
	}
	parts := strings.Split(s, ":")
	if len(parts) < 2 || len(parts) > 3 {
		return 0, fmt.Errorf("bad cpu time %q", s)
	}
	secStr := parts[len(parts)-1]
	if secStr == "" || strings.ContainsAny(secStr, "+-") {
		return 0, fmt.Errorf("bad seconds in %q", s)
	}
	sec, err := time.ParseDuration(secStr + "s") // exact decimal parse
	if err != nil || sec >= time.Minute {
		return 0, fmt.Errorf("bad seconds in %q", s)
	}
	total := time.Duration(days) * 24 * time.Hour
	units := []time.Duration{time.Minute, time.Hour}
	for i := len(parts) - 2; i >= 0; i-- {
		n, err := strconv.Atoi(parts[i])
		if err != nil || n < 0 {
			return 0, fmt.Errorf("bad field in %q", s)
		}
		total += time.Duration(n) * units[len(parts)-2-i]
	}
	return total + sec, nil
}
