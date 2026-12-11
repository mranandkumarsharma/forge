//go:build darwin

package host

import (
	"golang.org/x/sys/unix"

	"github.com/mranandkumarsharma/forge/internal/platform"
	"github.com/mranandkumarsharma/forge/internal/platform/macos"
)

func osSources() sources {
	return sources{
		osVersion: platform.OSVersion,
		cpuCount:  func() (int, error) { n, err := unix.SysctlUint32("hw.logicalcpu"); return int(n), err },
		memTotal:  func() (uint64, error) { return unix.SysctlUint64("hw.memsize") },
		memLevel:  func() (int, error) { n, err := unix.SysctlUint32("kern.memorystatus_level"); return int(n), err },
		pressure:  func() (int, error) { n, err := unix.SysctlUint32("vm.memory_pressure"); return int(n), err },
		ticks: func() (cpuTicks, error) {
			t, err := macos.HostCPUTicks()
			return cpuTicks{busy: t.Busy(), total: t.Total()}, err
		},
	}
}
