package rules

import (
	"strings"
	"testing"
	"time"

	"github.com/mranandkumarsharma/forge/internal/config"
	"github.com/mranandkumarsharma/forge/internal/correlate"
	"github.com/mranandkumarsharma/forge/internal/domain"
)

func sp(s string) *string { return &s }
func ip(i int) *int       { return &i }

func proc(pid int, name, cwd string) domain.Process {
	return domain.Process{ProcessKey: domain.ProcessKey{PID: pid, StartTime: time.UnixMilli(int64(pid))}, PPID: 1, Name: name, Cwd: sp(cwd), ExePath: sp("/usr/bin/" + name)}
}

// world is a small, healthy environment that individual tests break.
func world() Input {
	in := Input{
		Processes: []domain.Process{proc(10, "node", "/u/code/web"), proc(20, "ssh", "/"), proc(30, "postgres", "/")},
		Listeners: []domain.Listener{
			{Protocol: domain.TCP, Address: "127.0.0.1", Port: 3000, PID: ip(10), Source: "kernel"},
			{Protocol: domain.TCP, Address: "*", Port: 8080, PID: ip(20), Source: "kernel"},
			{Protocol: domain.TCP, Address: "*", Port: 5432, PID: ip(30), Source: "kernel"},
		},
		Docker: &domain.Docker{Engine: domain.DockerEngine{Kind: "colima"}, Containers: []domain.Container{
			{ID: "c1", Name: "api", Image: "api:dev", State: "running", Status: "Up 1 minute (healthy)", Health: sp("healthy"),
				Ports: []domain.PortBinding{{HostPort: 8080, ContainerPort: 80, Protocol: domain.TCP}}},
			{ID: "c2", Name: "migrate", Image: "api:dev", State: "exited", Status: "Exited (0) 1 hour ago"},
		}},
		Filesystems: []domain.Filesystem{
			{MountPoint: "/", ReadOnly: true, TotalBytes: 1000 << 30, AvailableBytes: 1 << 30}, // sealed system: ignored
			{MountPoint: "/System/Volumes/Data", TotalBytes: 1000 << 30, AvailableBytes: 500 << 30},
		},
		Expectations: []config.Expectation{
			{Name: "web", Port: 3000, Project: "/u/code/web"},
			{Name: "api", Port: 8080, Owner: "docker"},
			{Name: "db", Port: 5432, Owner: "postgres"},
		},
		Collected: map[string]bool{"ports": true, "processes": true, "docker": true},
	}
	in.Host = &domain.Host{MemTotal: 16 << 30, MemPressure: ip(1)}
	return in
}

func eval(in Input) []domain.Finding {
	in.Graph = correlate.Build(correlate.Input{
		Processes: in.Processes, Listeners: in.Listeners, Docker: in.Docker,
		Projects:   []domain.Project{{Root: "/u/code/web"}, {Root: "/u/code/other"}},
		Forwarders: map[string][]string{"colima": {"ssh"}},
	})
	return Evaluate(in)
}

func rulesOf(fs []domain.Finding) []string {
	var out []string
	for _, f := range fs {
		out = append(out, f.RuleID)
	}
	return out
}

// The most important property: a healthy environment produces no findings.
func TestHealthyEnvironmentHasNoFindings(t *testing.T) {
	if fs := eval(world()); len(fs) != 0 {
		t.Fatalf("false positives: %+v", fs)
	}
}

func TestNotListening(t *testing.T) {
	in := world()
	in.Listeners = in.Listeners[1:] // web on 3000 is gone
	fs := eval(in)
	if len(fs) != 1 || fs[0].RuleID != RuleNotListening || fs[0].Severity != domain.SeverityWarning {
		t.Fatalf("got %v", rulesOf(fs))
	}
}

func TestDockerExpectationExplainsStoppedContainer(t *testing.T) {
	in := world()
	in.Listeners = []domain.Listener{in.Listeners[0], in.Listeners[2]}
	in.Docker.Containers[0].State, in.Docker.Containers[0].Status = "exited", "Exited (137) 2 minutes ago"
	fs := eval(in)
	var nl *domain.Finding
	for i := range fs {
		if fs[i].RuleID == RuleNotListening {
			nl = &fs[i]
		}
	}
	if nl == nil {
		t.Fatalf("got %v", rulesOf(fs))
	}
	found := false
	for _, e := range nl.Evidence {
		found = found || strings.Contains(e.Value, "api publishes 8080 but is exited")
	}
	if !found {
		t.Errorf("evidence lacks container state: %+v", nl.Evidence)
	}
}

func TestUnexpectedOwners(t *testing.T) {
	in := world()
	in.Processes = append(in.Processes, proc(40, "mysqld", "/"), proc(50, "node", "/u/code/other"), proc(60, "ssh", "/"))
	in.Listeners = []domain.Listener{
		{Protocol: domain.TCP, Address: "*", Port: 5432, PID: ip(40)},         // wrong process name
		{Protocol: domain.TCP, Address: "127.0.0.1", Port: 3000, PID: ip(50)}, // wrong project
		{Protocol: domain.TCP, Address: "*", Port: 8080, PID: ip(60)},         // ssh, but container not running
	}
	in.Docker.Containers[0].State = "exited"
	fs := eval(in)
	n := 0
	for _, f := range fs {
		if f.RuleID == RuleUnexpectedOwner {
			n++
		}
	}
	if n != 3 {
		t.Fatalf("want 3 unexpected-owner findings, got %v", rulesOf(fs))
	}
}

func TestOwnerUnknownIsInfoNotWarning(t *testing.T) {
	in := world()
	in.Listeners[2].PID = nil
	fs := eval(in)
	if len(fs) != 1 || fs[0].RuleID != RuleOwnerUnknown || fs[0].Severity != domain.SeverityInfo || fs[0].Confidence != domain.ConfidenceLow {
		t.Fatalf("got %+v", fs)
	}
}

func TestNoExpectationFindingsWithoutPortData(t *testing.T) {
	in := world()
	in.Listeners = nil
	in.Collected["ports"] = false
	if fs := eval(in); len(fs) != 0 {
		t.Fatalf("rules guessed without port data: %v", rulesOf(fs))
	}
}

func TestContainers(t *testing.T) {
	in := world()
	in.Docker.Containers = append(in.Docker.Containers,
		domain.Container{ID: "c3", Name: "worker", State: "running", Status: "Up (unhealthy)", Health: sp("unhealthy")},
		domain.Container{ID: "c4", Name: "flaky", State: "restarting", Status: "Restarting (1) 3 seconds ago"},
		domain.Container{ID: "c5", Name: "crashed", State: "exited", Status: "Exited (2) 1 day ago"},
	)
	fs := eval(in)
	got := map[string]domain.Severity{}
	for i, f := range fs {
		got[f.RuleID] = f.Severity
		if i > 0 && f.Severity.Rank() > fs[i-1].Severity.Rank() {
			t.Errorf("not sorted by severity: %v", rulesOf(fs))
		}
	}
	want := map[string]domain.Severity{RuleContainerHealth: domain.SeverityError, RuleContainerRestart: domain.SeverityError, RuleContainerExited: domain.SeverityInfo}
	if len(got) != len(want) || len(fs) != 3 {
		t.Fatalf("got %v", rulesOf(fs))
	}
	for r, sev := range want {
		if got[r] != sev {
			t.Errorf("%s: severity %q, want %q", r, got[r], sev)
		}
	}
}

func TestDisk(t *testing.T) {
	in := world()
	in.Filesystems[1].AvailableBytes = 80 << 30 // 8%
	if fs := eval(in); len(fs) != 1 || fs[0].Severity != domain.SeverityWarning {
		t.Fatalf("8%%: %+v", fs)
	}
	in.Filesystems[1].AvailableBytes = 4 << 30
	if fs := eval(in); len(fs) != 1 || fs[0].Severity != domain.SeverityError {
		t.Fatalf("4GiB: %+v", fs)
	}
}

func TestMemoryPressure(t *testing.T) {
	in := world()
	in.Host.MemPressure = ip(4)
	if fs := eval(in); len(fs) != 1 || fs[0].Severity != domain.SeverityError {
		t.Fatalf("%+v", fs)
	}
}

func TestDirGrowth(t *testing.T) {
	in := world()
	in.Monitored = []config.MonitoredDir{{Path: "/cache", GrowthThreshold: 1 << 30}}
	prev := PriorDir{Usage: domain.DirUsage{Path: "/cache", AllocatedBytes: 1 << 30, Complete: true}, TakenAt: time.Now().Add(-time.Hour)}
	in.PriorDirs = map[string]PriorDir{"/cache": prev}

	in.Dirs = []domain.DirUsage{{Path: "/cache", AllocatedBytes: 3 << 30, Complete: true}}
	if fs := eval(in); len(fs) != 1 || fs[0].RuleID != RuleDirGrowth {
		t.Fatalf("growth: %v", rulesOf(fs))
	}
	in.Dirs[0].AllocatedBytes = (3 << 29) // +0.5 GiB, under threshold
	if fs := eval(in); len(fs) != 0 {
		t.Fatalf("under threshold: %v", rulesOf(fs))
	}
	in.Dirs[0] = domain.DirUsage{Path: "/cache", AllocatedBytes: 9 << 30, Complete: false}
	if fs := eval(in); len(fs) != 0 {
		t.Fatalf("incomplete measurement must not produce a finding: %v", rulesOf(fs))
	}
}

func TestFindingIDsAreStable(t *testing.T) {
	in := world()
	in.Listeners = in.Listeners[1:]
	a, b := eval(in), eval(in)
	if a[0].ID != b[0].ID || !strings.HasPrefix(a[0].ID, RuleNotListening+":") {
		t.Fatalf("ids %s vs %s", a[0].ID, b[0].ID)
	}
	for _, f := range a {
		if len(f.Evidence) == 0 || f.NextStep == "" || f.Confidence == "" {
			t.Errorf("finding missing evidence/next step/confidence: %+v", f)
		}
	}
}

func TestHTTPHealth(t *testing.T) {
	in := world()
	in.Expectations = []config.Expectation{{Name: "web", Port: 3000, URL: "http://localhost:3000/health"}, {Name: "gone", Port: 4000, URL: "http://localhost:4000/"}}
	in.Collected["http"] = true
	in.HTTPChecks = []domain.HTTPCheck{
		{Name: "web", URL: "http://localhost:3000/health", Status: 503, LatencyMS: 12},
		{Name: "gone", URL: "http://localhost:4000/", Error: "connection refused"},
	}
	fs := eval(in)
	var got []string
	for _, f := range fs {
		got = append(got, f.RuleID)
		if f.RuleID == RuleHTTPUnhealthy && (f.Severity != domain.SeverityError || !strings.Contains(f.Title, "HTTP 503")) {
			t.Errorf("finding = %+v", f)
		}
	}
	// web: listening but 503 -> unhealthy. gone: not listening -> only not-listening.
	if strings.Join(got, " ") != RuleHTTPUnhealthy+" "+RuleNotListening && strings.Join(got, " ") != RuleNotListening+" "+RuleHTTPUnhealthy {
		t.Fatalf("got %v", got)
	}
	in.HTTPChecks[0].Status = 200
	for _, f := range eval(in) {
		if f.RuleID == RuleHTTPUnhealthy {
			t.Fatal("healthy URL reported")
		}
	}
}

// While Docker does not answer, its port forwarder looks like any other
// program. That is missing data, not a wrong owner.
func TestDockerOwnerWithoutDockerData(t *testing.T) {
	in := world()
	in.Docker, in.Collected["docker"] = nil, false
	if fs := eval(in); len(fs) != 0 {
		t.Errorf("guessed without Docker data: %v", rulesOf(fs))
	}
	// A program that is no engine's forwarder is still a wrong owner.
	in.Listeners[1].PID = ip(30)
	if fs := eval(in); len(fs) != 1 || fs[0].RuleID != RuleUnexpectedOwner {
		t.Errorf("postgres on Docker's port: %v", rulesOf(fs))
	}
}

// 5 GiB is little for a Mac's disk, but a USB stick can be smaller.
func TestSmallVolumes(t *testing.T) {
	in := world()
	in.Filesystems = append(in.Filesystems, domain.Filesystem{MountPoint: "/Volumes/Stick", TotalBytes: 4 << 30, AvailableBytes: 3 << 30})
	if fs := eval(in); len(fs) != 0 {
		t.Errorf("75%% free: %+v", fs)
	}
	in.Filesystems[2].AvailableBytes = 100 << 20
	if fs := eval(in); len(fs) != 1 || fs[0].Severity != domain.SeverityError {
		t.Errorf("2%% free: %+v", fs)
	}
	in.Filesystems[2] = domain.Filesystem{MountPoint: "/Volumes/Small", TotalBytes: 60 << 30, AvailableBytes: 4 << 30}
	if fs := eval(in); len(fs) != 1 || fs[0].Severity != domain.SeverityError {
		t.Errorf("4 GiB of 60 free: %+v", fs)
	}
}
