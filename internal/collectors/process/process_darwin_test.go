//go:build darwin

package process

import (
	"context"
	"os"
	"testing"
	"time"
)

// TestRealSystem checks the collector against this machine.
func TestRealSystem(t *testing.T) {
	start := time.Now()
	procs, _, err := New(Options{CPUSample: 200 * time.Millisecond}).Collect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%d processes in %v", len(procs), time.Since(start))
	if len(procs) < 10 {
		t.Fatalf("only %d processes", len(procs))
	}
	wd, _ := os.Getwd()
	for _, p := range procs {
		if p.PID == os.Getpid() {
			if !p.Own || p.Cwd == nil || *p.Cwd != wd || p.RSSBytes == nil || p.CPUPercent == nil {
				t.Errorf("self = %+v", p)
			}
			if p.StartTime.After(time.Now()) || time.Since(p.StartTime) > time.Hour {
				t.Errorf("implausible start time %v", p.StartTime)
			}
			return
		}
	}
	t.Fatal("own process not found")
}
