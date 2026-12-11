package host

import (
	"context"
	"errors"
	"runtime"
	"testing"
	"time"
)

func fakeSources(levelErr error) sources {
	n := uint64(0)
	return sources{
		osVersion: func() (string, error) { return "15.2", nil },
		cpuCount:  func() (int, error) { return 8, nil },
		memTotal:  func() (uint64, error) { return 32 << 30, nil },
		memLevel:  func() (int, error) { return 25, levelErr },
		pressure:  func() (int, error) { return 0, nil },
		ticks: func() (cpuTicks, error) {
			n++ // each reading: +100 total, +25 busy
			return cpuTicks{busy: n * 25, total: n * 100}, nil
		},
	}
}

func TestCollect(t *testing.T) {
	c := &Collector{CPUSample: time.Millisecond, src: fakeSources(nil)}
	h, warns, err := c.Collect(context.Background())
	if err != nil || len(warns) != 0 {
		t.Fatalf("err=%v warns=%v", err, warns)
	}
	if *h.MemAvailable != 8<<30 || *h.CPUPercent != 25 || h.CPUCount != 8 {
		t.Errorf("host = %+v avail=%d cpu=%v", h, *h.MemAvailable, *h.CPUPercent)
	}
}

func TestDegradesToWarnings(t *testing.T) {
	c := &Collector{src: fakeSources(errors.New("nope"))}
	h, warns, err := c.Collect(context.Background())
	if err != nil || h.MemAvailable != nil || h.CPUPercent != nil || len(warns) != 1 {
		t.Fatalf("h=%+v warns=%v err=%v", h, warns, err)
	}
}

func TestRealHost(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip()
	}
	h, warns, err := New(100 * time.Millisecond).Collect(context.Background())
	if err != nil || len(warns) != 0 {
		t.Fatalf("err=%v warns=%v", err, warns)
	}
	if h.CPUCount < 1 || h.MemTotal < 1<<30 || h.CPUPercent == nil || *h.CPUPercent < 0 || *h.CPUPercent > 100 || h.MemAvailable == nil {
		t.Errorf("implausible host: %+v", h)
	}
}
