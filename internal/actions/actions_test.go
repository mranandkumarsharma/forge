package actions

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/mranandkumarsharma/forge/internal/discover"
	"github.com/mranandkumarsharma/forge/internal/domain"
	"github.com/mranandkumarsharma/forge/internal/engine"
	"github.com/mranandkumarsharma/forge/internal/live"
	"github.com/mranandkumarsharma/forge/internal/runner"
	"github.com/mranandkumarsharma/forge/internal/store"
)

// fakeOS models a process table; signals make processes exit.
type fakeOS struct {
	mu      sync.Mutex
	starts  map[int]int64 // pid -> start ms (absent = not running)
	signals []string
	ignore  bool // processes ignore SIGTERM
}

func (f *fakeOS) Identity(pid int) (int64, int, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	st, ok := f.starts[pid]
	if !ok {
		return 0, 0, "", syscall.ESRCH
	}
	return st, 501, "x", nil
}

func (f *fakeOS) Signal(pid int, sig syscall.Signal) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.signals = append(f.signals, sig.String())
	if sig == syscall.SIGKILL || !f.ignore {
		delete(f.starts, pid)
	}
	return nil
}

func (f *fakeOS) Self() (int, int, int) { return 900, 899, 501 }

type fakeDocker struct {
	ops     []string
	missing bool
}

func (d *fakeDocker) ContainerExists(context.Context, string) (bool, error) { return !d.missing, nil }
func (d *fakeDocker) ContainerOp(_ context.Context, id, op string) error {
	d.ops = append(d.ops, op+" "+id)
	return nil
}
func (d *fakeDocker) RemoveImage(context.Context, string) error  { return nil }
func (d *fakeDocker) RemoveVolume(context.Context, string) error { return nil }
func (d *fakeDocker) PruneBuildCache(context.Context) error      { return nil }

func sp(s string) *string { return &s }
func ip(i int) *int       { return &i }

var t0 = time.UnixMilli(1_700_000_000_000)

func proc(pid, uid int, name, cwd string) domain.Process {
	return domain.Process{ProcessKey: domain.ProcessKey{PID: pid, StartTime: t0.Add(time.Duration(pid) * time.Second)},
		PPID: 1, UID: uid, Own: uid == 501, Name: name, Cwd: sp(cwd), ExePath: sp("/usr/bin/" + name)}
}

func world() live.Result {
	snap := store.Snapshot{
		Processes: []domain.Process{
			proc(10, 501, "node", "/u/code/web"),   // dev server
			proc(11, 501, "Cursor", "/u/code/web"), // editor in the project, no port
			proc(20, 0, "postgres", "/"),           // another user
			proc(30, 501, "ssh", "/"),              // colima forwarder
			proc(40, 501, "loginwindow", "/"),      // critical
			proc(899, 501, "zsh", "/u/code/web"),   // Forge's parent
		},
		Listeners: []domain.Listener{
			{Protocol: domain.TCP, Address: "127.0.0.1", Port: 3000, PID: ip(10)},
			{Protocol: domain.TCP, Address: "*", Port: 5432, PID: ip(20)},
			{Protocol: domain.TCP, Address: "*", Port: 8080, PID: ip(30)},
			{Protocol: domain.TCP, Address: "*", Port: 9999},
		},
		Projects: []domain.Project{{Root: "/u/code/web"}},
		Docker: &domain.Docker{Engine: domain.DockerEngine{Kind: "colima"}, Containers: []domain.Container{
			{ID: "c1abcdef123456", Name: "api", Image: "api:dev", State: "running", ComposeWorkingDir: "/u/code/web",
				Ports: []domain.PortBinding{{HostPort: 8080, ContainerPort: 80, Protocol: domain.TCP}}},
			{ID: "c2", Name: "old", State: "exited"},
		}},
	}
	return live.Result{Analysis: engine.Analysis{Snap: snap, Graph: engine.Correlate(snap)}}
}

func planner(t *testing.T) (*Planner, *fakeOS, *fakeDocker, *store.Store) {
	t.Helper()
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "forge.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	f := &fakeOS{starts: map[int]int64{}}
	for _, p := range world().Snap.Processes {
		f.starts[p.PID] = p.StartTime.UnixMilli()
	}
	d := &fakeDocker{}
	return &Planner{Engine: NewEngine(st), OS: f, Docker: d, ExitWait: 300 * time.Millisecond}, f, d, st
}

func startOf(pid int) int64 { return t0.Add(time.Duration(pid) * time.Second).UnixMilli() }

func TestStopOwnProcess(t *testing.T) {
	p, f, _, st := planner(t)
	plan, err := p.Preview(context.Background(), Request{Kind: ProcessStop, PID: 10, StartTime: startOf(10)}, world())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(plan.Steps[0], "Stop node (PID 10") || !strings.Contains(plan.Steps[0], "project web") {
		t.Errorf("step = %q", plan.Steps[0])
	}
	if len(plan.Warnings) != 1 || !strings.Contains(plan.Warnings[0], "port 3000") {
		t.Errorf("warnings = %v", plan.Warnings)
	}
	if len(f.signals) != 0 {
		t.Fatal("preview sent a signal")
	}
	res, err := p.Execute(context.Background(), plan.ID)
	if err != nil || !res.OK || res.Steps[0].Detail != "exited" || f.signals[0] != "terminated" {
		t.Fatalf("res=%+v err=%v signals=%v", res, err, f.signals)
	}
	hist, _ := st.ActionHistory(context.Background(), 10)
	if len(hist) != 1 || hist[0].Kind != "process.stop" || !hist[0].OK {
		t.Errorf("audit = %+v", hist)
	}
	// Single use.
	if _, err := p.Execute(context.Background(), plan.ID); !errors.Is(err, ErrUnknownPlan) {
		t.Errorf("second execute: %v", err)
	}
}

func TestRefusals(t *testing.T) {
	p, _, _, _ := planner(t)
	for name, req := range map[string]Request{
		"other user":       {Kind: ProcessStop, PID: 20, StartTime: startOf(20)},
		"session critical": {Kind: ProcessStop, PID: 40, StartTime: startOf(40)},
		"forge's parent":   {Kind: ProcessStop, PID: 899, StartTime: startOf(899)},
		"no start time":    {Kind: ProcessStop, PID: 10},
		"pid reused":       {Kind: ProcessStop, PID: 10, StartTime: startOf(10) + 1},
		"not running":      {Kind: ProcessStop, PID: 12345, StartTime: 1},
		"unknown owner":    {Kind: PortFree, Port: 9999},
		"nothing on port":  {Kind: PortFree, Port: 1234},
		"stop exited ctr":  {Kind: ContainerStop, ContainerID: "c2"},
		"unknown action":   {Kind: "format.disk"},
	} {
		if _, err := p.Preview(context.Background(), req, world()); !errors.Is(err, ErrRefused) {
			t.Errorf("%s: err = %v, want refusal", name, err)
		}
	}
}

func TestIdentityRecheckedAtExecute(t *testing.T) {
	p, f, _, st := planner(t)
	plan, err := p.Preview(context.Background(), Request{Kind: ProcessStop, PID: 10, StartTime: startOf(10)}, world())
	if err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	f.starts[10] = startOf(10) + 5000 // node exited; PID 10 reused by something else
	f.mu.Unlock()
	res, _ := p.Execute(context.Background(), plan.ID)
	if res.OK || len(f.signals) != 0 || !strings.Contains(res.Steps[0].Detail, "different process") {
		t.Fatalf("res=%+v signals=%v", res, f.signals)
	}
	hist, _ := st.ActionHistory(context.Background(), 1)
	if len(hist) != 1 || hist[0].OK {
		t.Error("skipped action not recorded as failed")
	}
}

func TestStopThatDoesNotExit(t *testing.T) {
	p, f, _, _ := planner(t)
	f.ignore = true
	plan, _ := p.Preview(context.Background(), Request{Kind: ProcessStop, PID: 10, StartTime: startOf(10)}, world())
	res, _ := p.Execute(context.Background(), plan.ID)
	if res.OK || !strings.Contains(res.Steps[0].Detail, "Force stop") {
		t.Fatalf("res = %+v", res)
	}
	kill, _ := p.Preview(context.Background(), Request{Kind: ProcessKill, PID: 10, StartTime: startOf(10)}, world())
	if !strings.Contains(strings.Join(kill.Warnings, " "), "SIGKILL") {
		t.Errorf("force stop lacks warning: %v", kill.Warnings)
	}
	res, _ = p.Execute(context.Background(), kill.ID)
	if !res.OK || f.signals[len(f.signals)-1] != "killed" {
		t.Fatalf("kill: %+v %v", res, f.signals)
	}
}

func TestExpiredPlan(t *testing.T) {
	p, _, _, _ := planner(t)
	now := time.Now()
	p.now = func() time.Time { return now }
	plan, _ := p.Preview(context.Background(), Request{Kind: ProcessStop, PID: 10, StartTime: startOf(10)}, world())
	now = now.Add(PlanTTL + time.Second)
	if _, err := p.Execute(context.Background(), plan.ID); !errors.Is(err, ErrUnknownPlan) {
		t.Fatalf("expired plan executed: %v", err)
	}
}

func TestFreePortForwardedToContainer(t *testing.T) {
	p, f, d, _ := planner(t)
	plan, err := p.Preview(context.Background(), Request{Kind: PortFree, Port: 8080}, world())
	if err != nil {
		t.Fatal(err)
	}
	// The ssh forwarder is not stopped; the container behind it is.
	if len(plan.Steps) != 1 || !strings.Contains(plan.Steps[0], "Stop container api") {
		t.Fatalf("steps = %v", plan.Steps)
	}
	res, _ := p.Execute(context.Background(), plan.ID)
	if !res.OK || len(d.ops) != 1 || d.ops[0] != "stop c1abcdef123456" || len(f.signals) != 0 {
		t.Fatalf("res=%+v ops=%v signals=%v", res, d.ops, f.signals)
	}
}

func TestStopProjectSparesEditor(t *testing.T) {
	p, f, d, _ := planner(t)
	plan, err := p.Preview(context.Background(), Request{Kind: ProjectStop, Project: "/u/code/web"}, world())
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(plan.Steps, "\n")
	if len(plan.Steps) != 2 || !strings.Contains(joined, "Stop node") || !strings.Contains(joined, "Stop container api") {
		t.Fatalf("steps = %v", plan.Steps)
	}
	if !strings.Contains(strings.Join(plan.Warnings, " "), "Cursor (PID 11)") {
		t.Errorf("editor not listed as spared: %v", plan.Warnings)
	}
	res, _ := p.Execute(context.Background(), plan.ID)
	if !res.OK || len(f.signals) != 1 || len(d.ops) != 1 {
		t.Fatalf("res=%+v signals=%v ops=%v", res, f.signals, d.ops)
	}
}

func TestContainerVanishedBeforeExecute(t *testing.T) {
	p, _, d, _ := planner(t)
	plan, _ := p.Preview(context.Background(), Request{Kind: ContainerRestart, ContainerID: "c1abcdef123456"}, world())
	d.missing = true
	res, _ := p.Execute(context.Background(), plan.ID)
	if res.OK || len(d.ops) != 0 {
		t.Fatalf("res=%+v ops=%v", res, d.ops)
	}
}

// TestRealProcess stops an actual child process through the real OS layer.
func TestRealProcess(t *testing.T) {
	cmd := exec.Command("/bin/sleep", "60")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { cmd.Wait(); close(done) }()
	defer cmd.Process.Kill()

	osys := SystemOS{}
	start, uid, name, err := osys.Identity(cmd.Process.Pid)
	if err != nil || name != "sleep" {
		t.Fatalf("identity: %v %s", err, name)
	}
	pr := domain.Process{ProcessKey: domain.ProcessKey{PID: cmd.Process.Pid, StartTime: time.UnixMilli(start)}, UID: uid, Own: true, Name: name}
	snap := store.Snapshot{Processes: []domain.Process{pr}}
	res := live.Result{Analysis: engine.Analysis{Snap: snap, Graph: engine.Correlate(snap)}}

	p := &Planner{Engine: NewEngine(nil), OS: osys, ExitWait: 3 * time.Second}
	plan, err := p.Preview(context.Background(), Request{Kind: ProcessStop, PID: pr.PID, StartTime: start}, res)
	if err != nil {
		t.Fatal(err)
	}
	r, err := p.Execute(context.Background(), plan.ID)
	if err != nil || !r.OK {
		t.Fatalf("r=%+v err=%v", r, err)
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("process still running")
	}
}

type fakeStarter struct{ started []string }

func (f *fakeStarter) Start(_ context.Context, rn discover.Runnable) (runner.Started, error) {
	f.started = append(f.started, rn.Display)
	return runner.Started{PID: 4242}, nil
}
func (f *fakeStarter) LogPath(rn discover.Runnable) string { return "/logs/" + rn.Name + ".log" }

func TestStartProject(t *testing.T) {
	p, _, _, _ := planner(t)
	fs := &fakeStarter{}
	rn := discover.Runnable{ID: "r1", Project: "/u/code/web", Name: "dev", Kind: "process", Argv: []string{"/bin/sh", "-c", "true"}, Display: "npm run dev", Source: "package.json"}
	p.Runnables = func(root string) []discover.Runnable {
		if root == "/u/code/web" {
			return []discover.Runnable{rn}
		}
		return nil
	}
	p.Starter = fs
	plan, err := p.Preview(context.Background(), Request{Kind: ProjectStart, Project: "/u/code/web", Runnable: "r1"}, world())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(plan.Steps[0], "Run `npm run dev` in web") || !strings.Contains(strings.Join(plan.Warnings, " "), "already has servers running: node (PID 10)") {
		t.Fatalf("plan = %+v", plan)
	}
	if len(fs.started) != 0 {
		t.Fatal("started during preview")
	}
	// /u/code/web does not exist on this machine, so the re-check stops it.
	res, _ := p.Execute(context.Background(), plan.ID)
	if res.OK || len(fs.started) != 0 || !strings.Contains(res.Steps[0].Detail, "no longer exists") {
		t.Fatalf("res = %+v", res)
	}
	// Commands are looked up by ID; unknown IDs and projects are refused.
	for _, req := range []Request{
		{Kind: ProjectStart, Project: "/u/code/web", Runnable: "evil"},
		{Kind: ProjectStart, Project: "/etc", Runnable: "r1"},
	} {
		if _, err := p.Preview(context.Background(), req, world()); !errors.Is(err, ErrRefused) {
			t.Errorf("%+v: err = %v", req, err)
		}
	}
}
