//go:build !darwin

package network

import (
	"fmt"
	"runtime"

	"github.com/mranandkumarsharma/forge/internal/domain"
)

func readKernel() (tcp, udp []byte, err error) {
	return nil, nil, fmt.Errorf("socket table on %s: %w", runtime.GOOS, domain.ErrUnsupported)
}
