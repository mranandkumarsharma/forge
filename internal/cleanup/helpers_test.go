package cleanup

import (
	"github.com/mranandkumarsharma/forge/internal/engine"
	"github.com/mranandkumarsharma/forge/internal/live"
	"github.com/mranandkumarsharma/forge/internal/store"
)

func liveEmpty() live.Result {
	return live.Result{Analysis: engine.Analysis{Snap: store.Snapshot{}}}
}
