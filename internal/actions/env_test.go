package actions

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/mranandkumarsharma/forge/internal/devenv"
	"github.com/mranandkumarsharma/forge/internal/discover"
	"github.com/mranandkumarsharma/forge/internal/domain"
	"github.com/mranandkumarsharma/forge/internal/engine"
	"github.com/mranandkumarsharma/forge/internal/live"
	"github.com/mranandkumarsharma/forge/internal/runner"
	"github.com/mranandkumarsharma/forge/internal/store"
)

// envStarter records starts and fails the named services.
type envStarter struct {
	started []string
	fail    map[string]string
	onStart func(rn discover.Runnable)
}

func (s *envStarter) Start(_ context.Context, rn discover.Runnable) (runner.Started, error) {
	s.started = append(s.started, rn.Name)
	if msg := s.fail[rn.Name]; msg != "" {
		return runner.Started{}, errors.New(msg)
	}
	if s.onStart != nil {
		s.onStart(rn)
	}
	return runner.Started{Name: rn.Name}, nil
}
func (s *envStarter) LogPath(discover.Runnable) string { return "/log" }

type noRecords struct{}

func (noRecords) ForRunnable(string) (runner.Started, bool) { return runner.Started{}, false }

type oneRecord struct{ st runner.Started }

func (r oneRecord) ForRunnable(string) (runner.Started, bool) { return r.st, true }

func envPlanner(t *testing.T, body string) (*Planner, *envStarter, *store.Store, func(...func(*store.Snapshot)) live.Result, string) {
	t.Helper()
	p, _, _, st := planner(t)
	root, _ := filepath.EvalSymlinks(t.TempDir())
	if err := os.WriteFile(filepath.Join(root, devenv.FileName), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &envStarter{fail: map[string]string{}}
	p.Starter = s
	p.Env = &Environments{Observer: devenv.Observer{Registry: noRecords{}, Group: func(int) int { return 0 }},
		Compose: func(context.Context) ([]string, error) { return []string{"docker", "compose"}, nil }}
	return p, s, st, func(mods ...func(*store.Snapshot)) live.Result {
		snap := store.Snapshot{Projects: []domain.Project{{Root: root}}}
		for _, m := range mods {
			m(&snap)
		}
		return live.Result{Analysis: engine.Analysis{Snap: snap, Graph: engine.Correlate(snap)}}
	}, root
}

const chain = `services:
  migrate: {run: make migrate, once: true}
  api: {run: ./api, depends_on: [migrate]}
  web: {run: ./web, depends_on: [api]}
  other: {run: ./other}
`

func TestUpStartsInOrderAndRecords(t *testing.T) {
	p, s, _, res, root := envPlanner(t, chain)
	recorded := ""
	p.Env.Record = func(_ context.Context, r string) (string, error) { recorded = r; return "saved", nil }
	plan, err := p.Preview(context.Background(), Request{Kind: EnvUp, Project: root}, res())
	if err != nil {
		t.Fatal(err)
	}
	if len(s.started) != 0 {
		t.Fatal("preview started something")
	}
	if len(plan.Steps) != 5 || !strings.Contains(plan.Steps[0], "`make migrate`") {
		t.Fatalf("steps = %q", plan.Steps)
	}
	out, err := p.Execute(context.Background(), plan.ID)
	if err != nil || !out.OK || strings.Join(s.started, " ") != "migrate api web other" || recorded != root {
		t.Errorf("result %+v, %v; started %v; recorded %q", out, err, s.started, recorded)
	}
}

func TestUpSkipsDependentsOfAFailure(t *testing.T) {
	p, s, st, res, root := envPlanner(t, chain)
	s.fail["migrate"] = "failed. Last output:\npassword=hunter2"
	p.Env.Record = func(context.Context, string) (string, error) {
		t.Error("a failed start was saved as working")
		return "", nil
	}
	plan, err := p.Preview(context.Background(), Request{Kind: EnvUp, Project: root}, res())
	if err != nil {
		t.Fatal(err)
	}
	out, _ := p.Execute(context.Background(), plan.ID)
	if out.OK || strings.Join(s.started, " ") != "migrate other" {
		t.Errorf("ok=%v started=%v", out.OK, s.started)
	}
	// The user sees program output; the audit log does not keep it.
	if !strings.Contains(out.Steps[0].Detail, "hunter2") {
		t.Errorf("detail = %q", out.Steps[0].Detail)
	}
	hist, _ := st.ActionHistory(context.Background(), 1)
	if len(hist) != 1 || strings.Contains(hist[0].Steps[0].Detail, "hunter2") {
		t.Errorf("audit = %+v", hist)
	}
}

func TestUpChoosesWhatIsNeeded(t *testing.T) {
	spec, err := devenv.Parse("/p", []byte(chain))
	if err != nil {
		t.Fatal(err)
	}
	run := func(running ...string) map[string]devenv.Status {
		m := map[string]devenv.Status{}
		for _, n := range running {
			m[n] = devenv.Status{State: devenv.Running}
		}
		return m
	}
	if n := neededServices(spec.Services, run("api", "web", "other"), nil); len(n) != 0 {
		t.Errorf("all running, yet needed = %v", n)
	}
	if n := neededServices(spec.Services, run("api", "web"), nil); n["migrate"] || !n["other"] {
		t.Errorf("a migration must not rerun for an unrelated service: %v", n)
	}
	if n := neededServices(spec.Services, run("web", "other"), nil); !n["migrate"] || !n["api"] || n["web"] {
		t.Errorf("needed = %v", n)
	}
	if n := neededServices(spec.Services, run("api", "web", "other"), []string{"migrate"}); !n["migrate"] {
		t.Error("a task asked for by name must run")
	}
}

func TestUpPortConflict(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	p, s, _, res, root := envPlanner(t, "services: {api: {run: ./api, ready_timeout: 1s, port: "+strconv.Itoa(port)+"}}")
	f := p.OS.(*fakeOS)
	taken := res(func(snap *store.Snapshot) {
		snap.Processes = []domain.Process{proc(10, 501, "squatter", "/elsewhere")}
		snap.Listeners = []domain.Listener{{Protocol: domain.TCP, Address: "127.0.0.1", Port: port, PID: ip(10)}}
	})
	if _, err := p.Preview(context.Background(), Request{Kind: EnvUp, Project: root}, taken); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "squatter (PID 10)") {
		t.Fatalf("err = %v", err)
	}
	plan, err := p.Preview(context.Background(), Request{Kind: EnvUp, Project: root, FreePorts: true}, taken)
	if err != nil || !strings.Contains(plan.Steps[0], "Stop squatter (PID 10") {
		t.Fatalf("plan = %+v, %v", plan, err)
	}
	// The port is still held when the service's turn comes: do not start it.
	out, _ := p.Execute(context.Background(), plan.ID)
	if out.OK || len(s.started) != 0 || !strings.Contains(out.Steps[1].Detail, "in use now") {
		t.Errorf("out = %+v, started = %v", out, s.started)
	}
	ln.Close()

	// With the port free, up waits until the service listens.
	f.starts[10] = startOf(10)
	s.onStart = func(discover.Runnable) {
		l, err := net.Listen("tcp", ln.Addr().String())
		if err != nil {
			t.Error(err)
			return
		}
		t.Cleanup(func() { l.Close() })
	}
	plan, err = p.Preview(context.Background(), Request{Kind: EnvUp, Project: root}, res())
	if err != nil {
		t.Fatal(err)
	}
	if out, _ := p.Execute(context.Background(), plan.ID); !out.OK || !strings.Contains(out.Steps[0].Detail, "ready in") {
		t.Errorf("out = %+v", out)
	}
}

func TestUpRefusals(t *testing.T) {
	p, _, _, res, root := envPlanner(t, "services: {db: {compose: db}}")
	preview := func(project string, r live.Result) error {
		_, err := p.Preview(context.Background(), Request{Kind: EnvUp, Project: project}, r)
		return err
	}
	if err := preview("/etc", res()); err == nil || !strings.Contains(err.Error(), "not a discovered project") {
		t.Errorf("undiscovered project: %v", err)
	}
	if err := preview(root, res()); err == nil || !strings.Contains(err.Error(), "no Compose file") {
		t.Errorf("no compose file: %v", err)
	}
	os.WriteFile(filepath.Join(root, "compose.yaml"), []byte("services: {db: {image: x}}"), 0o600)
	if err := preview(root, res()); err == nil || !strings.Contains(err.Error(), "not reachable") {
		t.Errorf("no engine: %v", err)
	}
	withDocker := res(func(s *store.Snapshot) { s.Docker = &domain.Docker{} })
	p.Env.Compose = func(context.Context) ([]string, error) { return nil, errors.New("Docker Compose is not installed") }
	if err := preview(root, withDocker); err == nil || !strings.Contains(err.Error(), "not installed") {
		t.Errorf("no compose: %v", err)
	}
	p.Env.Compose = func(context.Context) ([]string, error) { return []string{"docker-compose"}, nil }
	plan, err := p.Preview(context.Background(), Request{Kind: EnvUp, Project: root}, withDocker)
	if err != nil || !strings.Contains(plan.Steps[0], "`docker-compose -f compose.yaml up -d --wait db`") {
		t.Errorf("plan = %+v, %v", plan.Steps, err)
	}
	os.Remove(filepath.Join(root, devenv.FileName))
	if err := preview(root, res()); !errors.Is(err, devenv.ErrNoFile) {
		t.Errorf("no file: %v", err)
	}
}

// groupOS is a process table whose group signals are recorded.
type groupOS struct {
	fakeOS
	group []int
	gone  bool
}

func (g *groupOS) Signal(pid int, sig syscall.Signal) error {
	if pid >= 0 {
		return g.fakeOS.Signal(pid, sig)
	}
	if g.gone {
		return syscall.ESRCH
	}
	if sig != 0 {
		g.group, g.gone = append(g.group, pid), true
	}
	return nil
}

func TestDownStopsTheGroupForgeStarted(t *testing.T) {
	p, _, _, res, root := envPlanner(t, "services: {api: {run: ./api, port: 3000}}")
	os := &groupOS{fakeOS: fakeOS{starts: map[int]int64{10: startOf(10)}}}
	p.OS = os
	p.Env.Observer.Registry = oneRecord{runner.Started{PID: 10, StartMS: startOf(10), Display: "./api"}}
	world := res(func(s *store.Snapshot) { s.Processes = []domain.Process{proc(10, 501, "sh", root)} })
	plan, err := p.Preview(context.Background(), Request{Kind: EnvDown, Project: root}, world)
	if err != nil || len(plan.Steps) != 1 {
		t.Fatalf("plan = %+v, %v", plan, err)
	}
	if out, _ := p.Execute(context.Background(), plan.ID); !out.OK || len(os.group) != 1 || os.group[0] != -10 {
		t.Errorf("out = %+v, group signals = %v", out, os.group)
	}

	// The PID is reused between preview and confirmation: nothing is signalled.
	os.gone, os.group = false, nil
	plan, _ = p.Preview(context.Background(), Request{Kind: EnvDown, Project: root}, world)
	os.starts[10]++
	if out, _ := p.Execute(context.Background(), plan.ID); out.OK || len(os.group) != 0 {
		t.Errorf("signalled a different process: %+v %v", out, os.group)
	}
}

// kill(-1) would signal every process the user owns.
func TestGroupStepRefusesUnsafePIDs(t *testing.T) {
	p, _, _, _ := planner(t)
	for _, pid := range []int{-5, 0, 1, 899, 900} {
		if _, err := p.groupStep("x", runner.Started{PID: pid, StartMS: 1}); !errors.Is(err, ErrRefused) {
			t.Errorf("PID %d: %v", pid, err)
		}
	}
	if _, err := p.groupStep("x", runner.Started{PID: 50}); !errors.Is(err, ErrRefused) {
		t.Errorf("record without a start time: %v", err)
	}
}

func TestDownLeavesOthersAlone(t *testing.T) {
	p, _, _, res, root := envPlanner(t, "services: {api: {run: ./api, port: 3000}}")
	world := res(func(s *store.Snapshot) {
		s.Processes = []domain.Process{proc(10, 501, "node", "/elsewhere")}
		s.Listeners = []domain.Listener{{Protocol: domain.TCP, Address: "*", Port: 3000, PID: ip(10)}}
	})
	if _, err := p.Preview(context.Background(), Request{Kind: EnvDown, Project: root}, world); !errors.Is(err, ErrNothingToDo) {
		t.Errorf("err = %v", err)
	}
}

func TestRepairCopyNeverReplaces(t *testing.T) {
	p, _, _, _, root := envPlanner(t, chain)
	os.WriteFile(filepath.Join(root, ".env.example"), []byte("A=1\n"), 0o644)
	fix := []Repair{{Dir: root, From: ".env.example", To: ".env"}}
	plan, err := p.PreviewRepairs(root, fix)
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(root, ".env"), []byte("mine"), 0o600)
	if out, _ := p.Execute(context.Background(), plan.ID); out.OK {
		t.Error("replaced an existing .env")
	}
	os.Remove(filepath.Join(root, ".env"))
	plan, _ = p.PreviewRepairs(root, fix)
	if out, _ := p.Execute(context.Background(), plan.ID); !out.OK {
		t.Errorf("out = %+v", out)
	}
	if info, err := os.Stat(filepath.Join(root, ".env")); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("info = %v, %v", info, err)
	}
	if _, err := p.Preview(context.Background(), Request{Kind: ProjectRepair, Project: root}, world()); err == nil {
		t.Error("repairs must not be reachable through Preview, which the API exposes")
	}
}

// One program can hold two of the ports. It is stopped once.
func TestFreePortsStopsAnOwnerOnce(t *testing.T) {
	p, _, _, res, root := envPlanner(t, "services: {api: {run: ./api, port: 41001}, web: {run: ./web, port: 41002}}")
	taken := res(func(snap *store.Snapshot) {
		snap.Processes = []domain.Process{proc(10, 501, "squatter", "/elsewhere")}
		snap.Listeners = []domain.Listener{{Protocol: domain.TCP, Address: "*", Port: 41001, PID: ip(10)}, {Protocol: domain.TCP, Address: "*", Port: 41002, PID: ip(10)}}
	})
	plan, err := p.Preview(context.Background(), Request{Kind: EnvUp, Project: root, FreePorts: true}, taken)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(strings.Join(plan.Steps, "\n"), "Stop squatter"); n != 1 {
		t.Errorf("steps = %q", plan.Steps)
	}
}
