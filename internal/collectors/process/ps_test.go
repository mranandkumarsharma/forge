package process

import (
	"testing"
	"time"
)

func TestParseCPUTime(t *testing.T) {
	good := map[string]time.Duration{
		"0:00.00":      0,
		"0:01.50":      1500 * time.Millisecond,
		"613:49.00":    613*time.Minute + 49*time.Second,
		"1:02:03":      time.Hour + 2*time.Minute + 3*time.Second,
		"2-01:00:00.5": 49*time.Hour + 500*time.Millisecond,
	}
	for in, want := range good {
		if got, err := parseCPUTime(in); err != nil || got != want {
			t.Errorf("%q = %v, %v; want %v", in, got, err, want)
		}
	}
	for _, in := range []string{"", "12", "a:00", "1:60.00", "x-1:00", "1:2:3:4"} {
		if _, err := parseCPUTime(in); err == nil {
			t.Errorf("%q: expected error", in)
		}
	}
}

func TestParsePS(t *testing.T) {
	out := []byte("    1  29552  34:50.62\n  100 383792 613:49.00\n\ngarbage line here extra\n  7 notanumber 0:00.00\n")
	rows, bad := parsePS(out)
	if bad != 2 || len(rows) != 2 {
		t.Fatalf("rows=%v malformed=%d", rows, bad)
	}
	if r := rows[1]; r.RSSBytes != 29552*1024 || time.Duration(r.CPUTimeNs) != 34*time.Minute+50620*time.Millisecond {
		t.Errorf("pid 1 = %+v", r)
	}
}
