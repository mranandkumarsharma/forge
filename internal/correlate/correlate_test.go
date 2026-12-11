package correlate

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mranandkumarsharma/forge/internal/domain"
)

func sp(s string) *string { return &s }
func ip(i int) *int       { return &i }

func proc(pid, ppid int, name string, exe, cwd *string) domain.Process {
	return domain.Process{ProcessKey: domain.ProcessKey{PID: pid, StartTime: time.UnixMilli(int64(pid))}, PPID: ppid, Name: name, ExePath: exe, Cwd: cwd}
}

func fixture() Input {
	return Input{
		Projects: []domain.Project{{Root: "/u/code/shop"}, {Root: "/u/code/shop/tools"}, {Root: "/u/code/api"}},
		Processes: []domain.Process{
			proc(10, 1, "node", sp("/opt/homebrew/bin/node"), sp("/u/code/shop/web")),   // cwd -> shop (medium)
			proc(11, 1, "api", sp("/u/code/api/bin/api"), sp("/")),                      // exe -> api (high)
			proc(12, 10, "esbuild", sp("/opt/homebrew/bin/esbuild"), sp("/tmp")),        // ancestor node -> shop (low)
			proc(13, 1, "make", sp("/usr/bin/make"), sp("/u/code/shop/tools/gen")),      // nested project wins
			proc(14, 1, "shopping", sp("/Applications/Shopping.app/x"), sp("/Users/u")), // name similarity: no link
			proc(20, 1, "ssh", sp("/usr/bin/ssh"), sp("/")),                             // colima forwarder
			proc(21, 1, "ssh", sp("/usr/bin/ssh"), sp("/")),                             // user's own ssh -L tunnel
		},
		Listeners: []domain.Listener{
			{Protocol: domain.TCP, Address: "127.0.0.1", Port: 3000, PID: ip(10), Source: "kernel"},
			{Protocol: domain.TCP, Address: "*", Port: 8080, PID: ip(20), Source: "kernel"},
			{Protocol: domain.TCP, Address: "127.0.0.1", Port: 5432, PID: ip(21), Source: "kernel"}, // tunnel, not published
			{Protocol: domain.TCP, Address: "*", Port: 9000, Source: "kernel"},                      // owner unknown
		},
		Docker: &domain.Docker{
			Engine: domain.DockerEngine{Kind: "colima"},
			Containers: []domain.Container{
				{ID: "c1", Name: "shop-web-1", State: "running", ComposeWorkingDir: "/u/code/shop",
					Ports: []domain.PortBinding{{HostIP: "0.0.0.0", HostPort: 8080, ContainerPort: 80, Protocol: domain.TCP}, {HostIP: "::", HostPort: 8080, ContainerPort: 80, Protocol: domain.TCP}}},
				{ID: "c2", Name: "db", State: "exited", Mounts: []domain.Mount{{Type: "bind", Source: "/u/code/api/data"}},
					Ports: []domain.PortBinding{{HostPort: 5432, ContainerPort: 5432, Protocol: domain.TCP}}},
			},
		},
		Forwarders: map[string][]string{"colima": {"ssh", "limactl"}},
	}
}

func TestProcessProjects(t *testing.T) {
	g := Build(fixture())
	want := map[int]struct {
		root string
		conf domain.Confidence
	}{
		10: {"/u/code/shop", domain.ConfidenceMedium},
		11: {"/u/code/api", domain.ConfidenceHigh},
		12: {"/u/code/shop", domain.ConfidenceLow},
		13: {"/u/code/shop/tools", domain.ConfidenceMedium},
	}
	for _, p := range fixture().Processes {
		l, ok := g.ProcessProject[p.ProcessKey]
		w, expect := want[p.PID]
		if ok != expect || (ok && (l.Root != w.root || l.Confidence != w.conf)) {
			t.Errorf("pid %d: got %+v (linked=%v), want %+v (linked=%v)", p.PID, l, ok, w, expect)
		}
	}
}

func TestContainers(t *testing.T) {
	g := Build(fixture())
	if l := g.ContainerProject["c1"]; l.Root != "/u/code/shop" || l.Confidence != domain.ConfidenceHigh {
		t.Errorf("c1 project = %+v", l)
	}
	if l := g.ContainerProject["c2"]; l.Root != "/u/code/api" || l.Confidence != domain.ConfidenceMedium {
		t.Errorf("c2 project = %+v", l)
	}
	if c, ok := g.ListenerContainer["tcp:*:8080"]; !ok || c.ID != "c1" {
		t.Errorf("forwarder listener not linked to c1: %+v", g.ListenerContainer)
	}
	// Exited container's port is not published; the ssh tunnel on 5432 must
	// not be attributed to it even though the forwarder name matches.
	if _, ok := g.ListenerContainer["tcp:127.0.0.1:5432"]; ok {
		t.Error("ssh tunnel wrongly linked to a container")
	}
	if _, ok := g.PortContainer["tcp:5432"]; ok {
		t.Error("exited container's port treated as published")
	}
	publishes := 0
	for _, r := range g.Relationships {
		if r.Relation == "publishes" {
			publishes++
		}
	}
	if publishes != 1 {
		t.Errorf("IPv4+IPv6 bindings should be one publishes relationship, got %d", publishes)
	}
}

func TestEveryRelationshipHasEvidence(t *testing.T) {
	for _, r := range Build(fixture()).Relationships {
		if len(r.Evidence) == 0 || r.Evidence[0] == "" || r.Confidence == "" {
			t.Errorf("relationship without evidence: %+v", r)
		}
	}
}

func TestFindRoot(t *testing.T) {
	roots := projectRoots([]domain.Project{{Root: "/u/code/shop"}, {Root: "/u/code/shop/tools"}})
	cases := map[string]string{
		"/u/code/shop":           "/u/code/shop",
		"/u/code/shop/web/x.go":  "/u/code/shop",
		"/u/code/shop/tools/a/b": "/u/code/shop/tools", // most specific wins
		"/u/code/shopping":       "",                   // sibling with a shared prefix
		"/u/code":                "",
		"relative/u/code/shop":   "",
	}
	for path, want := range cases {
		got, ok := findRoot(path, roots)
		if got != want || ok != (want != "") {
			t.Errorf("findRoot(%q) = %q, %v; want %q", path, got, ok, want)
		}
	}
}

// TestSymlinkedProjectRoot: the kernel reports resolved paths, so a project
// configured through a symlink (macOS /var -> /private/var, or ~/code on an
// external volume) must still match its processes.
func TestSymlinkedProjectRoot(t *testing.T) {
	real := t.TempDir()
	if err := os.MkdirAll(filepath.Join(real, "shop", "web"), 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "code")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	configured := filepath.Join(link, "shop")
	resolved, _ := filepath.EvalSymlinks(filepath.Join(real, "shop", "web"))

	g := Build(Input{
		Projects:  []domain.Project{{Root: configured}},
		Processes: []domain.Process{proc(10, 1, "node", nil, sp(resolved))},
	})
	l, ok := g.ProcessProject[domain.ProcessKey{PID: 10, StartTime: time.UnixMilli(10)}]
	if !ok || l.Root != configured {
		t.Fatalf("got %+v (linked=%v), want root %s as configured", l, ok, configured)
	}
}
