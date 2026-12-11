// Package host collects machine-level CPU and memory facts.
package host

import (
	"context"
	"runtime"
	"time"

	"github.com/mranandkumarsharma/forge/internal/domain"
)

// Name is the collector's stable name.
const Name = "host"

// cpuTicks are cumulative busy and total ticks across all CPUs.
type cpuTicks struct{ busy, total uint64 }

type sources struct {
	osVersion func() (string, error)
	cpuCount  func() (int, error)
	memTotal  func() (uint64, error)
	memLevel  func() (int, error) // kern.memorystatus_level: percent available
	pressure  func() (int, error) // vm.memory_pressure
	ticks     func() (cpuTicks, error)
}

// Collector gathers host facts. CPUSample is the interval between CPU
// readings; zero skips CPU measurement.
type Collector struct {
	CPUSample time.Duration
	src       sources
}

func New(cpuSample time.Duration) *Collector {
	return &Collector{CPUSample: cpuSample, src: osSources()}
}

// Collect returns the host summary. Only OS version, CPU count, and total
// memory are required; the rest degrade to warnings.
func (c *Collector) Collect(ctx context.Context) (domain.Host, []domain.Warning, error) {
	var h domain.Host
	var warns []domain.Warning
	var err error
	h.Arch = runtime.GOARCH
	if h.OSVersion, err = c.src.osVersion(); err != nil {
		return h, nil, err
	}
	if h.CPUCount, err = c.src.cpuCount(); err != nil {
		return h, nil, err
	}
	if h.MemTotal, err = c.src.memTotal(); err != nil {
		return h, nil, err
	}
	if lvl, err := c.src.memLevel(); err == nil && lvl >= 0 && lvl <= 100 {
		avail := h.MemTotal * uint64(lvl) / 100
		h.MemAvailable = &avail
	} else {
		warns = append(warns, domain.Warning{Kind: domain.WarnUnavailable, Message: "available memory unknown: kern.memorystatus_level unreadable"})
	}
	if p, err := c.src.pressure(); err == nil {
		h.MemPressure = &p
	}

	if c.CPUSample > 0 {
		a, err := c.src.ticks()
		if err != nil {
			warns = append(warns, domain.Warning{Kind: domain.WarnUnavailable, Message: "host CPU unknown: " + err.Error()})
			return h, warns, nil
		}
		t := time.NewTimer(c.CPUSample)
		select {
		case <-ctx.Done():
			t.Stop()
			return h, nil, ctx.Err()
		case <-t.C:
		}
		b, err := c.src.ticks()
		if err == nil && b.total > a.total && b.busy >= a.busy {
			v := float64(b.busy-a.busy) / float64(b.total-a.total) * 100
			h.CPUPercent = &v
		} else {
			warns = append(warns, domain.Warning{Kind: domain.WarnUnavailable, Message: "host CPU unknown: no tick progress"})
		}
	}
	return h, warns, nil
}
