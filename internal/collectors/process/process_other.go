//go:build !darwin

package process

import (
	"context"
	"fmt"
	"runtime"

	"github.com/mranandkumarsharma/forge/internal/domain"
)

func osSources() sources {
	unsupported := fmt.Errorf("process collection on %s: %w", runtime.GOOS, domain.ErrUnsupported)
	return sources{
		list:     func() ([]entry, error) { return nil, unsupported },
		taskInfo: func(int) (usage, error) { return usage{}, unsupported },
		exePath:  func(int) (string, error) { return "", unsupported },
		cwd:      func(int) (string, error) { return "", unsupported },
		ps:       func(context.Context) (map[int]psUsage, error) { return nil, unsupported },
	}
}
