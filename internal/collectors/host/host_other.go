//go:build !darwin

package host

import (
	"fmt"
	"runtime"

	"github.com/mranandkumarsharma/forge/internal/domain"
)

func osSources() sources {
	err := fmt.Errorf("host collection on %s: %w", runtime.GOOS, domain.ErrUnsupported)
	return sources{
		osVersion: func() (string, error) { return "", err },
		cpuCount:  func() (int, error) { return 0, err },
		memTotal:  func() (uint64, error) { return 0, err },
		memLevel:  func() (int, error) { return 0, err },
		pressure:  func() (int, error) { return 0, err },
		ticks:     func() (cpuTicks, error) { return cpuTicks{}, err },
	}
}
