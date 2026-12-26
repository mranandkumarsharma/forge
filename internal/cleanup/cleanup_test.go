package cleanup

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mranandkumarsharma/forge/internal/actions"
	"github.com/mranandkumarsharma/forge/internal/collectors/docker"
	"github.com/mranandkumarsharma/forge/internal/domain"
)

func fill(t *testing.T, dir string, n int) {
	t.Helper()
	os.MkdirAll(dir, 0o700)
	if err := os.WriteFile(filepath.Join(dir, "blob"), make([]byte, n), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestScanAndTrash(t *testing.T) {
	home := t.TempDir()
	proj := filepath.Join(home, "code", "web")
	fill(t, filepath.Join(proj, "node_modules", "react"), 300_000)
	fill(t, filepath.Join(home, "Library", "Caches", "go-build", "ab"), 200_000)
	// A symlinked cache is never followed or offered.
	outside := t.TempDir()
	fill(t, outside, 900_000)
	os.MkdirAll(filepath.Join(home, ".npm"), 0o700)
	os.Symlink(outside, filepath.Join(home, ".npm", "_cacache"))

	s := &Scanner{Home: home}
	scan := s.Run(context.Background(), []domain.Project{{Root: proj}}, map[string]bool{proj: true}, nil)
	if len(scan.Candidates) != 2 {
		t.Fatalf("candidates = %+v", scan.Candidates)
	}
	var nm, gb Candidate
	for _, c := range scan.Candidates {
		switch c.Kind {
		case KindDeps:
			nm = c
		case KindCache:
			gb = c
		}
	}
	if nm.Bytes < 300_000 || nm.Warning == "" || gb.Title != "Go build cache" || gb.Why == "" {
		t.Errorf("node_modules=%+v go-build=%+v", nm, gb)
	}
	if scan.Total != nm.Bytes+gb.Bytes {
		t.Error("total does not add up")
	}

	// Remove both through the actions engine, as the UI does.
	p := &actions.Planner{Engine: actions.NewEngine(nil), Cleanup: s.Items}
	plan, err := p.Preview(context.Background(), actions.Request{Kind: actions.Cleanup, Candidates: []string{nm.ID, gb.ID}}, liveEmpty())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(plan.Steps, "\n"), "Move node_modules in web to the Trash") || len(plan.Warnings) != 1 {
		t.Errorf("plan = %+v", plan)
	}
	res, err := p.Execute(context.Background(), plan.ID)
	if err != nil || !res.OK {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if _, err := os.Stat(filepath.Join(proj, "node_modules")); !errors.Is(err, os.ErrNotExist) {
		t.Error("node_modules still in place")
	}
	if _, err := os.Stat(filepath.Join(home, ".Trash", "web node_modules", "react", "blob")); err != nil {
		t.Errorf("not in Trash with its project name: %v", err)
	}
	if _, err := os.Stat(filepath.Join(outside, "blob")); err != nil {
		t.Error("symlink target touched")
	}

	if _, err := p.Preview(context.Background(), actions.Request{Kind: actions.Cleanup, Candidates: []string{"nope"}}, liveEmpty()); !errors.Is(err, actions.ErrRefused) {
		t.Errorf("unknown candidate: %v", err)
	}
}

func TestTrashNeverOverwrites(t *testing.T) {
	home := t.TempDir()
	for i := 0; i < 3; i++ {
		fill(t, filepath.Join(home, "proj", "node_modules"), 10)
		if _, err := Trash(home, filepath.Join(home, "proj", "node_modules")); err != nil {
			t.Fatal(err)
		}
	}
	entries, _ := os.ReadDir(filepath.Join(home, ".Trash"))
	if len(entries) != 3 {
		t.Fatalf("trash has %d entries, want 3", len(entries))
	}
}

func TestDockerCandidates(t *testing.T) {
	var du docker.DiskUsage
	json.Unmarshal([]byte(`{
	  "Images": [
	    {"Id": "sha256:used", "RepoTags": ["api:dev"], "Size": 500, "SharedSize": 100, "Containers": 1},
	    {"Id": "sha256:aaaaaaaaaaaaaaaa", "RepoTags": ["old:1"], "Size": 400, "SharedSize": 150, "Containers": 0},
	    {"Id": "sha256:unknown", "Size": 400, "Containers": -1}
	  ],
	  "Volumes": [
	    {"Name": "db_data", "UsageData": {"Size": 1000, "RefCount": 0}},
	    {"Name": "in_use", "UsageData": {"Size": 1000, "RefCount": 1}}
	  ],
	  "BuildCache": [{"Size": 70, "InUse": false}, {"Size": 30, "InUse": true}, {"Size": 5, "Shared": true}]
	}`), &du)
	cs := dockerCandidates(du)
	if len(cs) != 3 {
		t.Fatalf("got %+v", cs)
	}
	if cs[0].Kind != KindImage || cs[0].Bytes != 250 || !strings.Contains(cs[0].Title, "old:1") {
		t.Errorf("image = %+v", cs[0])
	}
	if cs[1].Kind != KindVolume || cs[1].Warning == "" {
		t.Errorf("volume = %+v", cs[1])
	}
	if cs[2].Kind != KindBuildCache || cs[2].Bytes != 70 {
		t.Errorf("build cache = %+v", cs[2])
	}
}

// macOS can refuse access to the Trash. That is an error to report, not a
// name to try again for ever.
func TestTrashWithoutPermission(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root can read everything")
	}
	home := t.TempDir()
	dir := filepath.Join(home, "proj", "node_modules")
	fill(t, dir, 10)
	trash := filepath.Join(home, ".Trash")
	os.Mkdir(trash, 0o000)
	t.Cleanup(func() { os.Chmod(trash, 0o700) })
	done := make(chan error, 1)
	go func() { _, err := Trash(home, dir); done <- err }()
	select {
	case err := <-done:
		if err == nil {
			t.Error("no error")
		}
		if _, err := os.Stat(dir); err != nil {
			t.Errorf("the folder is gone: %v", err)
		}
	case <-time.After(2 * time.Second):
		os.Chmod(trash, 0o700) // let the loop end
		t.Fatal("Trash never returned")
	}
}
