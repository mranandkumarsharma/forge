package app

import (
	"path/filepath"

	"github.com/mranandkumarsharma/forge/internal/platform"
	"github.com/mranandkumarsharma/forge/internal/runner"
)

// newRunner is the runner shared by forge top and the dashboard, so both
// see the same started processes and logs.
func newRunner(p platform.Paths) *runner.Runner {
	return &runner.Runner{LogDir: p.LogDir, Registry: filepath.Join(p.DataDir, "started.json")}
}
