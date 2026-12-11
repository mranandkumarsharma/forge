// Package host collects machine-level CPU and memory facts.
//
// Host CPU utilization is not measured here: macOS updates the host tick
// counters (HOST_CPU_LOAD_INFO) in bursts about once per second, so short
// samples read zero (docs/platform-notes.md). It is derived from per-process
// CPU instead; see HostCPUFromProcesses.
package host

import (
	"context"
	"runtime"

	"github.com/mranandkumarsharma/forge/internal/domain"
)

// Name is the collector's stable name.
const Name = "host"

type sources struct {
	osVersion func() (string, error)
	cpuCount  func() (int, error)
	memTotal  func() (uint64, error)
	memLevel  func() (int, error) // kern.memorystatus_level: percent available
	pressure  func() (int, error) // vm.memory_pressure
}

// Collector gathers host facts.
type Collector struct{ src sources }

func New() *Collector { return &Collector{src: osSources()} }

// Collect returns the host summary. OS version, CPU count, and total memory
// are required; the rest degrade to warnings.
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
	return h, warns, nil
}

// HostCPUFromProcesses sets h.CPUPercent to the summed CPU of processes
// over the sampling interval, divided by the CPU count (0-100). It excludes
// the kernel and processes that exited during sampling, so it slightly
// understates true utilization. It leaves CPUPercent nil if no process had
// a CPU measurement.
func HostCPUFromProcesses(h *domain.Host, ps []domain.Process) {
	if h == nil || h.CPUCount <= 0 {
		return
	}
	var sum float64
	measured := false
	for _, p := range ps {
		if p.CPUPercent != nil {
			sum += *p.CPUPercent
			measured = true
		}
	}
	if !measured {
		return
	}
	v := min(sum/float64(h.CPUCount), 100)
	h.CPUPercent = &v
}
