package baseline

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mranandkumarsharma/forge/internal/devenv"
	"github.com/mranandkumarsharma/forge/internal/domain"
	"github.com/mranandkumarsharma/forge/internal/store"
)

func find(cs []Change, kind, subject string) *Change {
	for i := range cs {
		if cs[i].Kind == kind && cs[i].Subject == subject {
			return &cs[i]
		}
	}
	return nil
}

func TestDiff(t *testing.T) {
	a := State{
		Tools:      map[string]string{"node": "20.1.0", "go": "1.27"},
		Containers: map[string]Container{"db": {Image: "postgres:15", ImageID: "a"}, "cache": {Image: "redis", ImageID: "x"}, "q": {Image: "nats"}},
		Ports:      map[string]string{"5432": "container db", "3000": "node"},
		Files:      map[string]string{"package.json": "1", "old": "1"},
	}
	b := State{
		Tools:      map[string]string{"node": "22.0.0", "go": "1.27"},
		Containers: map[string]Container{"db": {Image: "postgres:16", ImageID: "b"}, "cache": {Image: "redis", ImageID: "y"}, "q": {Image: "nats", ImageID: "z"}},
		Ports:      map[string]string{"5432": "postgres (outside the project)", "3000": "node", "4000": "node"},
		Files:      map[string]string{"package.json": "2"},
	}
	cs, skipped := Diff(a, b)
	if len(skipped) != 0 || len(cs) != 7 {
		t.Fatalf("%d changes, skipped %v: %+v", len(cs), skipped, cs)
	}
	if cs[0].Kind != "tool" || cs[0].Before != "20.1.0" || cs[0].After != "22.0.0" {
		t.Errorf("first = %+v", cs[0])
	}
	if c := find(cs, "container", "cache"); c == nil || !strings.Contains(c.Detail, "same tag") {
		t.Errorf("rebuilt image = %+v", c)
	}
	if find(cs, "container", "q") != nil {
		t.Error("an unknown image ID is not a difference")
	}
	if c := find(cs, "port", "4000"); c == nil || c.Detail == "" {
		t.Errorf("new port = %+v", c)
	}
}

// Docker being stopped must not read as "every container was removed".
func TestUnobservedIsNotAChange(t *testing.T) {
	a := State{Tools: map[string]string{}, Containers: map[string]Container{"db": {Image: "x"}}, Ports: map[string]string{"1": "x"}, System: map[string]string{"Docker engine": "1"}}
	b := State{Tools: map[string]string{}}
	cs, skipped := Diff(a, b)
	if len(cs) != 0 || strings.Join(skipped, " ") != "container port" {
		t.Errorf("changes %+v, skipped %v", cs, skipped)
	}
}

func TestCaptureKeepsNamesNotValues(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir()) // the kernel reports resolved paths
	os.WriteFile(filepath.Join(root, ".env"), []byte("TOKEN=topsecret\n"), 0o600)
	os.WriteFile(filepath.Join(root, "Makefile"), []byte("all:\n\techo topsecret\n"), 0o600)
	pid := 10
	snap := store.Snapshot{
		Processes: []domain.Process{{ProcessKey: domain.ProcessKey{PID: pid}, Name: "node", Cwd: &root}},
		Listeners: []domain.Listener{{Protocol: domain.TCP, Port: 3000, PID: &pid}, {Protocol: domain.TCP, Port: 60000, PID: &pid}},
		Runs:      []domain.CollectorRun{{Collector: "ports", Status: domain.RunOK}, {Collector: "processes", Status: domain.RunOK}},
	}
	s := Capture(context.Background(), root, snap, devenv.Observer{}, []string{"9999"})
	b, _ := json.Marshal(s)
	if strings.Contains(string(b), "topsecret") {
		t.Error("state contains file contents")
	}
	if len(s.Env[".env"].Names) != 1 || s.Files["Makefile"] == "" || s.Containers != nil {
		t.Errorf("state = %s", b)
	}
	// Temporary ports are noise; a port recorded earlier is always compared.
	if len(s.Ports) != 2 || s.Ports["3000"] != "node" || s.Ports["9999"] != "" {
		t.Errorf("ports = %v", s.Ports)
	}
	var back State
	if err := json.Unmarshal(b, &back); err != nil || !Equal(s, back) {
		t.Errorf("a stored state differs from itself: %v", err)
	}
}
