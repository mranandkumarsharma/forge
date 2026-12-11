package engine

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/mranandkumarsharma/forge/internal/config"
	"github.com/mranandkumarsharma/forge/internal/domain"
	"github.com/mranandkumarsharma/forge/internal/store"
)

// TestReuseSkipsWalks checks that Reuse replaces directory and project walks
// with earlier results, including their collector status.
func TestReuseSkipsWalks(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "fresh"), 0o700)
	os.WriteFile(filepath.Join(root, "fresh", "go.mod"), nil, 0o600)
	cfg := config.Default()
	cfg.Projects.Roots = []string{root}
	cfg.MonitoredDirs = []config.MonitoredDir{{Path: root, GrowthThreshold: 1 << 30}}

	prev := &store.Snapshot{
		Projects: []domain.Project{{Root: "/old/project", Markers: []string{".git"}}},
		Dirs:     []domain.DirUsage{{Path: root, AllocatedBytes: 42, Complete: true}},
		Runs:     []domain.CollectorRun{{Collector: "projects", Status: domain.RunPartial, Warnings: []domain.Warning{{Message: "old warning"}}}},
	}
	a, err := Analyze(context.Background(), cfg, nil, "test", Options{Reuse: prev})
	if err != nil {
		t.Fatal(err)
	}
	if len(a.Snap.Projects) != 1 || a.Snap.Projects[0].Root != "/old/project" || a.Snap.Dirs[0].AllocatedBytes != 42 {
		t.Fatalf("walks not reused: projects=%v dirs=%v", a.Snap.Projects, a.Snap.Dirs)
	}
	carried := false
	for _, r := range a.Snap.Runs {
		carried = carried || (r.Collector == "projects" && len(r.Warnings) == 1)
	}
	if !carried {
		t.Error("reused collector status not carried over")
	}

	fresh, err := Analyze(context.Background(), cfg, nil, "test", Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(fresh.Snap.Projects) != 1 || fresh.Snap.Projects[0].Root != filepath.Join(root, "fresh") {
		t.Fatalf("fresh analysis did not discover: %v", fresh.Snap.Projects)
	}
}
