package host

import (
	"context"
	"errors"
	"runtime"
	"testing"

	"github.com/mranandkumarsharma/forge/internal/domain"
)

func fakeSources(levelErr error) sources {
	return sources{
		osVersion: func() (string, error) { return "15.2", nil },
		cpuCount:  func() (int, error) { return 8, nil },
		memTotal:  func() (uint64, error) { return 32 << 30, nil },
		memLevel:  func() (int, error) { return 25, levelErr },
		pressure:  func() (int, error) { return 0, nil },
	}
}

func TestCollect(t *testing.T) {
	h, warns, err := (&Collector{src: fakeSources(nil)}).Collect(context.Background())
	if err != nil || len(warns) != 0 || *h.MemAvailable != 8<<30 || h.CPUCount != 8 || h.CPUPercent != nil {
		t.Fatalf("h=%+v warns=%v err=%v", h, warns, err)
	}
}

func TestDegradesToWarnings(t *testing.T) {
	h, warns, err := (&Collector{src: fakeSources(errors.New("nope"))}).Collect(context.Background())
	if err != nil || h.MemAvailable != nil || len(warns) != 1 {
		t.Fatalf("h=%+v warns=%v err=%v", h, warns, err)
	}
}

func TestHostCPUFromProcesses(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	h := &domain.Host{CPUCount: 4}
	HostCPUFromProcesses(h, []domain.Process{{CPUPercent: f(150)}, {CPUPercent: f(50)}, {}})
	if h.CPUPercent == nil || *h.CPUPercent != 50 {
		t.Errorf("cpu = %v, want 50", h.CPUPercent)
	}
	h = &domain.Host{CPUCount: 4}
	HostCPUFromProcesses(h, []domain.Process{{}})
	if h.CPUPercent != nil {
		t.Error("no measurements must leave CPU unknown")
	}
	h = &domain.Host{CPUCount: 1}
	HostCPUFromProcesses(h, []domain.Process{{CPUPercent: f(130)}})
	if *h.CPUPercent != 100 {
		t.Errorf("cpu not capped: %v", *h.CPUPercent)
	}
}

func TestRealHost(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip()
	}
	h, warns, err := New().Collect(context.Background())
	if err != nil || len(warns) != 0 || h.CPUCount < 1 || h.MemTotal < 1<<30 || h.MemAvailable == nil {
		t.Fatalf("h=%+v warns=%v err=%v", h, warns, err)
	}
}
