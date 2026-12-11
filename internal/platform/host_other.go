//go:build !darwin

package platform

import (
	"fmt"
	"runtime"

	"github.com/mranandkumarsharma/forge/internal/domain"
)

// OSVersion is only implemented for macOS.
func OSVersion() (string, error) {
	return "", fmt.Errorf("%s: %w", runtime.GOOS, domain.ErrUnsupported)
}
