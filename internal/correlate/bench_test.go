package correlate

import (
	"fmt"
	"testing"
	"time"

	"github.com/mranandkumarsharma/forge/internal/domain"
)

// BenchmarkBuild correlates a large machine: 5,000 processes, 500 listeners,
// 300 projects, 100 containers.
func BenchmarkBuild(b *testing.B) {
	in := Input{Forwarders: map[string][]string{"colima": {"ssh"}}, Docker: &domain.Docker{Engine: domain.DockerEngine{Kind: "colima"}}}
	for i := 0; i < 300; i++ {
		in.Projects = append(in.Projects, domain.Project{Root: fmt.Sprintf("/Users/u/code/p%03d", i)})
	}
	for i := 0; i < 5000; i++ {
		cwd := fmt.Sprintf("/Users/u/code/p%03d/sub", i%400) // some outside any project
		exe := "/usr/bin/x"
		in.Processes = append(in.Processes, domain.Process{ProcessKey: domain.ProcessKey{PID: i + 2, StartTime: time.Unix(int64(i), 0)}, PPID: max(i/3, 1), Name: "x", Cwd: &cwd, ExePath: &exe})
	}
	for i := 0; i < 500; i++ {
		pid := i*7 + 2
		in.Listeners = append(in.Listeners, domain.Listener{Protocol: domain.TCP, Address: "*", Port: 10000 + i, PID: &pid})
	}
	for i := 0; i < 100; i++ {
		in.Docker.Containers = append(in.Docker.Containers, domain.Container{ID: fmt.Sprint(i), Name: fmt.Sprint(i), State: "running",
			ComposeWorkingDir: fmt.Sprintf("/Users/u/code/p%03d", i), Ports: []domain.PortBinding{{HostPort: 10000 + i, ContainerPort: 80, Protocol: domain.TCP}}})
	}
	b.ReportAllocs()
	for b.Loop() {
		Build(in)
	}
}
