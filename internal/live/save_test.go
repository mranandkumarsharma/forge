package live

import (
	"context"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mranandkumarsharma/forge/internal/domain"
	"github.com/mranandkumarsharma/forge/internal/engine"
	"github.com/mranandkumarsharma/forge/internal/store"
)

// A full disk is when a dashboard is needed most. Not being able to save
// history must not take the live view away.
func TestFailedSaveKeepsLiveData(t *testing.T) {
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "forge.db"))
	if err != nil {
		t.Fatal(err)
	}
	st.Close() // every write fails from here on
	var calls atomic.Int32
	var opts []engine.Options
	s, c := fakeService(t, st, 0, &calls, &opts)
	for i := range 3 {
		r, err := s.Current(context.Background())
		if err != nil {
			t.Fatalf("refresh %d: %v", i, err)
		}
		last := r.Snap.Runs
		if len(last) == 0 || last[len(last)-1].Status != domain.RunFailed || !strings.Contains(last[len(last)-1].Error, "not saved") {
			t.Errorf("refresh %d does not say that history is not saved: %+v", i, last)
		}
		c.add(3 * time.Second)
	}
	// Folders are measured only for saved snapshots, not on each refresh.
	if opts[0].Reuse != nil || opts[1].Reuse == nil || opts[2].Reuse == nil {
		t.Error("each refresh measures all folders again")
	}
}
