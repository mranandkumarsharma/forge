package actions

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/mranandkumarsharma/forge/internal/correlate"
	"github.com/mranandkumarsharma/forge/internal/discover"
	"github.com/mranandkumarsharma/forge/internal/domain"
	"github.com/mranandkumarsharma/forge/internal/live"
	"github.com/mranandkumarsharma/forge/internal/runner"
)

// OS is the process interface; replaced in tests.
type OS interface {
	// Identity returns a running process's start time (ms), UID, and name.
	Identity(pid int) (startMs int64, uid int, name string, err error)
	Signal(pid int, sig syscall.Signal) error
	// Self returns Forge's PID, parent PID, and UID.
	Self() (pid, ppid, uid int)
}

// Docker is the container interface; *docker.Control implements it.
type Docker interface {
	ContainerExists(ctx context.Context, id string) (bool, error)
	ContainerOp(ctx context.Context, id, op string) error
	RemoveImage(ctx context.Context, id string) error
	RemoveVolume(ctx context.Context, name string) error
	PruneBuildCache(ctx context.Context) error
}

// Planner builds plans from current observations.
type Planner struct {
	*Engine
	OS     OS
	Docker Docker
	// Cleanup resolves cleanup candidate IDs to steps; nil disables cleanup.
	Cleanup func(ctx context.Context, ids []string) ([]CleanupItem, error)
	// ExitWait is how long a stop waits to confirm the process exited.
	ExitWait time.Duration
	// Runnables lists start commands for a project; Starter runs one.
	// Both nil disables starting.
	Runnables func(root string) []discover.Runnable
	Starter   Starter
	// Env enables env.up and env.down; nil disables them.
	Env *Environments
}

// Starter runs a start command; *runner.Runner implements it.
type Starter interface {
	Start(ctx context.Context, rn discover.Runnable) (runner.Started, error)
	LogPath(rn discover.Runnable) string
}

// CleanupItem is one previewed cleanup removal.
type CleanupItem struct {
	Describe string
	Verify   func(ctx context.Context) error
	Run      func(ctx context.Context) (string, error)
	Warning  string
}

// critical are session processes Forge refuses to signal even when they
// belong to the user.
var critical = map[string]bool{"launchd": true, "loginwindow": true, "WindowServer": true, "kernel_task": true}

// Preview builds a plan for req against the observations in res.
func (p *Planner) Preview(ctx context.Context, req Request, res live.Result) (Plan, error) {
	snap, g := res.Snap, res.Graph
	switch req.Kind {
	case ProcessStop, ProcessKill:
		proc, err := findProcess(snap.Processes, req.PID, req.StartTime)
		if err != nil {
			return Plan{}, err
		}
		sig, verb := syscall.SIGTERM, "Stop"
		if req.Kind == ProcessKill {
			sig, verb = syscall.SIGKILL, "Force stop"
		}
		st, err := p.processStep(proc, sig, verb, projectOf(g, proc))
		if err != nil {
			return Plan{}, err
		}
		var warns []string
		if req.Kind == ProcessKill {
			warns = append(warns, "Force stop (SIGKILL) gives the process no chance to save work or clean up. Prefer Stop first.")
		}
		warns = append(warns, portsWarning(snap.Listeners, proc.PID)...)
		return p.register(req.Kind, fmt.Sprintf("%s %s (PID %d)", verb, proc.Name, proc.PID), []step{st}, warns)

	case ContainerStop, ContainerStart, ContainerRestart:
		c, err := findContainer(snap.Docker, req.ContainerID)
		if err != nil {
			return Plan{}, err
		}
		op := strings.TrimPrefix(string(req.Kind), "container.")
		if op == "start" && c.State == "running" {
			return Plan{}, fmt.Errorf("%w: container %s is already running", ErrRefused, c.Name)
		}
		if op != "start" && c.State != "running" {
			return Plan{}, fmt.Errorf("%w: container %s is not running (%s)", ErrRefused, c.Name, c.State)
		}
		return p.register(req.Kind, fmt.Sprintf("%s container %s", capitalize(op), c.Name), []step{p.containerStep(c, op)}, nil)

	case PortFree:
		return p.previewPort(req.Port, res)

	case ProjectStop:
		return p.previewProject(req.Project, res)

	case ProjectStart:
		return p.previewStart(req, res)

	case EnvUp:
		return p.previewUp(ctx, req, res)

	case EnvDown:
		return p.previewDown(ctx, req, res)

	case Cleanup:
		if p.Cleanup == nil {
			return Plan{}, fmt.Errorf("%w: cleanup is not available", ErrRefused)
		}
		items, err := p.Cleanup(ctx, req.Candidates)
		if err != nil {
			return Plan{}, err
		}
		var steps []step
		var warns []string
		for _, it := range items {
			steps = append(steps, step{describe: it.Describe, verify: it.Verify, run: it.Run})
			if it.Warning != "" {
				warns = append(warns, it.Warning)
			}
		}
		return p.register(Cleanup, fmt.Sprintf("Clean up %d item(s)", len(steps)), steps, warns)
	}
	return Plan{}, fmt.Errorf("%w: unknown action %q", ErrRefused, req.Kind)
}

func (p *Planner) previewPort(port int, res live.Result) (Plan, error) {
	steps, warns, err := p.portSteps(port, res)
	if err != nil {
		return Plan{}, err
	}
	return p.register(PortFree, fmt.Sprintf("Free port %d", port), steps, warns)
}

// portSteps stops everything listening on a TCP port.
func (p *Planner) portSteps(port int, res live.Result) ([]step, []string, error) {
	if port < 1 || port > 65535 {
		return nil, nil, fmt.Errorf("%w: invalid port %d", ErrRefused, port)
	}
	procs := processIndex(res.Snap.Processes)
	var steps []step
	var warns []string
	seenPID, seenCtr := map[int]bool{}, map[string]bool{}
	for _, l := range res.Snap.Listeners {
		if l.Protocol != domain.TCP || l.Port != port {
			continue
		}
		if c, ok := res.Graph.ListenerContainer[correlate.ListenerKey(l)]; ok {
			if !seenCtr[c.ID] {
				seenCtr[c.ID] = true
				steps = append(steps, p.containerStep(c, "stop"))
			}
			continue
		}
		if l.PID == nil {
			return nil, nil, fmt.Errorf("%w: the owner of port %d is not visible to Forge", ErrRefused, port)
		}
		proc, ok := procs[*l.PID]
		if !ok || seenPID[proc.PID] {
			continue
		}
		seenPID[proc.PID] = true
		st, err := p.processStep(proc, syscall.SIGTERM, "Stop", projectOf(res.Graph, proc))
		if err != nil {
			return nil, nil, err
		}
		steps = append(steps, st)
	}
	if len(steps) == 0 {
		return nil, nil, fmt.Errorf("%w: nothing is listening on TCP port %d", ErrRefused, port)
	}
	if len(steps) > 1 {
		warns = append(warns, fmt.Sprintf("Port %d has %d owners; all will be stopped.", port, len(steps)))
	}
	return steps, warns, nil
}

// previewStart runs one of the project's own start commands. The command
// is looked up server-side by ID; clients cannot supply commands.
func (p *Planner) previewStart(req Request, res live.Result) (Plan, error) {
	if p.Runnables == nil || p.Starter == nil {
		return Plan{}, fmt.Errorf("%w: starting projects is not available", ErrRefused)
	}
	root := filepath.Clean(req.Project)
	known := false
	for _, pr := range res.Snap.Projects {
		known = known || filepath.Clean(pr.Root) == root
	}
	if !known {
		return Plan{}, fmt.Errorf("%w: not a discovered project", ErrRefused)
	}
	var rn discover.Runnable
	for _, r := range p.Runnables(root) {
		if r.ID == req.Runnable {
			rn = r
		}
	}
	if rn.ID == "" {
		return Plan{}, fmt.Errorf("%w: that start command is no longer in the project's files", ErrRefused)
	}
	var warns, running []string
	listening := map[int]bool{}
	for _, l := range res.Snap.Listeners {
		if l.PID != nil {
			listening[*l.PID] = true
		}
	}
	for _, proc := range res.Snap.Processes {
		if l, ok := res.Graph.ProcessProject[proc.ProcessKey]; ok && l.Root == root && listening[proc.PID] {
			running = append(running, fmt.Sprintf("%s (PID %d)", proc.Name, proc.PID))
		}
	}
	if len(running) > 0 && rn.Kind == "process" {
		warns = append(warns, "This project already has servers running: "+strings.Join(running, ", ")+". Starting another may fail on a busy port.")
	}
	if rn.Kind == "process" {
		warns = append(warns, "Runs in the background and keeps running after Forge closes. Stop it with Stop project.")
	}
	desc := fmt.Sprintf("Run `%s` in %s (from %s); output to %s", rn.Display, filepath.Base(root), rn.Source, p.Starter.LogPath(rn))
	st := step{
		describe: desc,
		verify: func(context.Context) error {
			if info, err := os.Stat(root); err != nil || !info.IsDir() {
				return fmt.Errorf("%s no longer exists", root)
			}
			_, err := runner.LookPath(rn.Argv[0])
			return err
		},
		run: func(ctx context.Context) (string, error) {
			s, err := p.Starter.Start(ctx, rn)
			if err != nil {
				return "", err
			}
			if s.PID > 0 {
				return fmt.Sprintf("started (PID %d)", s.PID), nil
			}
			return "started", nil
		},
	}
	return p.register(ProjectStart, fmt.Sprintf("Start %s: %s", filepath.Base(root), rn.Display), []step{st}, warns)
}

// previewProject stops a project's servers: its processes that own
// listening ports and its running containers. Other linked processes (for
// example an editor whose working directory is the project) are listed but
// not stopped.
func (p *Planner) previewProject(root string, res live.Result) (Plan, error) {
	if root == "" {
		return Plan{}, fmt.Errorf("%w: no project given", ErrRefused)
	}
	root = filepath.Clean(root)
	listening := map[int]bool{}
	for _, l := range res.Snap.Listeners {
		if l.PID != nil {
			listening[*l.PID] = true
		}
	}
	var steps []step
	var skipped []string
	for _, proc := range res.Snap.Processes {
		link, ok := res.Graph.ProcessProject[proc.ProcessKey]
		if !ok || link.Root != root {
			continue
		}
		if !listening[proc.PID] || link.Confidence == domain.ConfidenceLow {
			skipped = append(skipped, fmt.Sprintf("%s (PID %d)", proc.Name, proc.PID))
			continue
		}
		st, err := p.processStep(proc, syscall.SIGTERM, "Stop", root)
		if err != nil {
			skipped = append(skipped, fmt.Sprintf("%s (PID %d): %v", proc.Name, proc.PID, errors.Unwrap(err)))
			continue
		}
		steps = append(steps, st)
	}
	if res.Snap.Docker != nil {
		for _, c := range res.Snap.Docker.Containers {
			if l, ok := res.Graph.ContainerProject[c.ID]; ok && l.Root == root && c.State == "running" {
				steps = append(steps, p.containerStep(c, "stop"))
			}
		}
	}
	var warns []string
	if len(skipped) > 0 {
		sort.Strings(skipped)
		warns = append(warns, "Not stopped (no listening port, low-confidence link, or protected): "+strings.Join(skipped, ", "))
	}
	if len(steps) == 0 {
		return Plan{}, fmt.Errorf("%w: no running servers or containers found for %s", ErrRefused, filepath.Base(root))
	}
	return p.register(ProjectStop, "Stop project "+filepath.Base(root), steps, warns)
}

// processStep validates that Forge may signal proc and builds the step.
func (p *Planner) processStep(proc domain.Process, sig syscall.Signal, verb, project string) (step, error) {
	self, parent, uid := p.OS.Self()
	switch {
	case proc.UID != uid || !proc.Own:
		return step{}, fmt.Errorf("%w: %s (PID %d) belongs to another user", ErrRefused, proc.Name, proc.PID)
	case proc.PID <= 1, proc.PID == self, proc.PID == parent:
		return step{}, fmt.Errorf("%w: Forge will not stop PID %d (%s)", ErrRefused, proc.PID, proc.Name)
	case critical[proc.Name]:
		return step{}, fmt.Errorf("%w: %s is required by your login session", ErrRefused, proc.Name)
	}
	start := proc.StartTime.UnixMilli()
	desc := fmt.Sprintf("%s %s (PID %d, started %s)", verb, proc.Name, proc.PID, proc.StartTime.Format("Jan 2 15:04:05"))
	if project != "" {
		desc += " · project " + filepath.Base(project)
	}
	wait := p.ExitWait
	return step{
		describe: desc,
		verify: func(context.Context) error {
			got, _, _, err := p.OS.Identity(proc.PID)
			if err != nil {
				return fmt.Errorf("process %d is no longer running", proc.PID)
			}
			if got != start {
				return fmt.Errorf("PID %d now belongs to a different process", proc.PID)
			}
			return nil
		},
		run: func(ctx context.Context) (string, error) {
			if err := p.OS.Signal(proc.PID, sig); err != nil {
				return "", err
			}
			// Check at least once, then poll until the wait runs out.
			deadline := time.Now().Add(wait)
			for {
				if got, _, _, err := p.OS.Identity(proc.PID); err != nil || got != start {
					return "exited", nil
				}
				if !time.Now().Before(deadline) {
					break
				}
				select {
				case <-ctx.Done():
					return "signal sent", nil
				case <-time.After(100 * time.Millisecond):
				}
			}
			if sig == syscall.SIGKILL {
				return "signal sent", nil
			}
			return "", fmt.Errorf("signal sent, but it is still running after %v; try Force stop", wait)
		},
	}, nil
}

func (p *Planner) containerStep(c domain.Container, op string) step {
	return step{
		describe: fmt.Sprintf("%s container %s (%s, %s)", capitalize(op), c.Name, shortID(c.ID), c.Image),
		verify: func(ctx context.Context) error {
			ok, err := p.Docker.ContainerExists(ctx, c.ID)
			if err != nil {
				return err
			}
			if !ok {
				return fmt.Errorf("container %s no longer exists", c.Name)
			}
			return nil
		},
		run: func(ctx context.Context) (string, error) {
			if err := p.Docker.ContainerOp(ctx, c.ID, op); err != nil {
				return "", err
			}
			return map[string]string{"start": "started", "stop": "stopped", "restart": "restarted"}[op], nil
		},
	}
}

func findProcess(ps []domain.Process, pid int, startMs int64) (domain.Process, error) {
	if startMs == 0 {
		return domain.Process{}, fmt.Errorf("%w: a process start time is required to identify it safely", ErrRefused)
	}
	for _, proc := range ps {
		if proc.PID == pid {
			if proc.StartTime.UnixMilli() != startMs {
				return domain.Process{}, fmt.Errorf("%w: PID %d now belongs to a different process", ErrRefused, pid)
			}
			return proc, nil
		}
	}
	return domain.Process{}, fmt.Errorf("%w: process %d is no longer running", ErrRefused, pid)
}

func findContainer(d *domain.Docker, id string) (domain.Container, error) {
	if d == nil {
		return domain.Container{}, fmt.Errorf("%w: Docker is not available", ErrRefused)
	}
	for _, c := range d.Containers {
		if c.ID == id {
			return c, nil
		}
	}
	return domain.Container{}, fmt.Errorf("%w: container not found", ErrRefused)
}

func projectOf(g correlate.Graph, proc domain.Process) string {
	if l, ok := g.ProcessProject[proc.ProcessKey]; ok && l.Confidence != domain.ConfidenceLow {
		return l.Root
	}
	return ""
}

func portsWarning(ls []domain.Listener, pid int) []string {
	var ports []string
	for _, l := range ls {
		if l.PID != nil && *l.PID == pid && l.Protocol == domain.TCP {
			ports = append(ports, fmt.Sprint(l.Port))
		}
	}
	if len(ports) == 0 {
		return nil
	}
	return []string{"It is listening on port " + strings.Join(ports, ", ") + "; anything using it will lose its connection."}
}

func processIndex(ps []domain.Process) map[int]domain.Process {
	m := make(map[int]domain.Process, len(ps))
	for _, p := range ps {
		m[p.PID] = p
	}
	return m
}

func shortID(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

func capitalize(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
