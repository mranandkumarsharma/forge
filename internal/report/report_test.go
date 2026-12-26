package report

import (
	"testing"
	"time"

	"github.com/mranandkumarsharma/forge/internal/correlate"
	"github.com/mranandkumarsharma/forge/internal/domain"
	"github.com/mranandkumarsharma/forge/internal/store"
)

// "/c/app" with port 13000 and "/c/app1" with port 3000 read the same when
// written one after the other.
func TestPortsOfSimilarProjects(t *testing.T) {
	var snap store.Snapshot
	for i, p := range []struct {
		root string
		port int
	}{{"/c/app", 13000}, {"/c/app1", 3000}} {
		pid := 10 + i
		snap.Projects = append(snap.Projects, domain.Project{Root: p.root})
		snap.Processes = append(snap.Processes, domain.Process{ProcessKey: domain.ProcessKey{PID: pid, StartTime: time.UnixMilli(1)}, Name: "node", Cwd: &p.root})
		snap.Listeners = append(snap.Listeners, domain.Listener{Protocol: domain.TCP, Address: "*", Port: p.port, PID: &pid})
	}
	g := correlate.Build(correlate.Input{Processes: snap.Processes, Listeners: snap.Listeners, Projects: snap.Projects})
	for i, v := range BuildProjects(snap, g, 0, nil, false).Projects {
		if len(v.Ports) != 1 || v.Ports[0] != []int{13000, 3000}[i] {
			t.Errorf("%s: ports = %v", v.Root, v.Ports)
		}
	}
}
