//go:build !darwin

package filesystem

import (
	"context"
	"fmt"
	"runtime"

	"github.com/mranandkumarsharma/forge/internal/domain"
)

func Mounts(ctx context.Context) ([]domain.Filesystem, []domain.Warning, error) {
	return nil, nil, fmt.Errorf("mounts on %s: %w", runtime.GOOS, domain.ErrUnsupported)
}
