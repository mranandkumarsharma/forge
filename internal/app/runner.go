package app

import (
	"path/filepath"

	"github.com/mranandkumarsharma/forge/internal/actions"
	"github.com/mranandkumarsharma/forge/internal/platform"
	"github.com/mranandkumarsharma/forge/internal/runner"
)

// newRunner is the runner shared by forge top and the dashboard, so both
// see the same started processes and logs.
func newRunner(p platform.Paths) *runner.Runner {
	return &runner.Runner{LogDir: p.LogDir, Registry: filepath.Join(p.DataDir, "started.json"),
		ProcessStart: func(pid int) (int64, error) {
			ms, _, _, err := actions.SystemOS{}.Identity(pid)
			return ms, err
		}}
}
