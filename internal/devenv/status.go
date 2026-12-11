package devenv

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/mranandkumarsharma/forge/internal/collectors/docker"
	"github.com/mranandkumarsharma/forge/internal/collectors/httpcheck"
	"github.com/mranandkumarsharma/forge/internal/correlate"
	"github.com/mranandkumarsharma/forge/internal/domain"
	"github.com/mranandkumarsharma/forge/internal/runner"
	"github.com/mranandkumarsharma/forge/internal/store"
)

// State is how a service compares with its declaration.
type State string

const (
	Running   State = "running"
	Stopped   State = "stopped"
	Unhealthy State = "unhealthy" // running, but not ready or on the wrong port
	Conflict  State = "conflict"  // something else holds its port
	Task      State = "task"      // runs once during `forge up`; has no state
	Unknown   State = "unknown"   // could not be observed
)

// Status is one service's observed state.
type Status struct {
	Name   string `json:"name"`
	Kind   string `json:"kind"` // process | compose | task
	State  State  `json:"state"`
	Detail string `json:"detail,omitempty"`
	Port   int    `json:"port,omitempty"`
	URL    string `json:"url,omitempty"`
	Log    string `json:"log,omitempty"` // set when Forge started it

	// Processes are the service's own: those listening on its port from
	// inside the project, or in the process group Forge started.
	Processes []domain.Process  `json:"-"`
	Container *domain.Container `json:"-"`
	// Started is the record of a process Forge started that still runs.
	Started *runner.Started `json:"-"`
}

// Registry finds what Forge started; *runner.Runner implements it.
type Registry interface {
	ForRunnable(id string) (runner.Started, bool)
}

// Observer holds the observations a snapshot does not contain.
type Observer struct {
	Registry Registry
	// Group returns a process's group ID, or 0 if unknown. Forge starts
	// each service in its own group.
	Group func(pid int) int
	// Check requests health URLs; nil uses httpcheck.
	Check func(ctx context.Context, ts []httpcheck.Target) ([]domain.HTTPCheck, []domain.Warning, error)
}

// Evaluate compares each service with what is running.
func (o Observer) Evaluate(ctx context.Context, s Spec, snap store.Snapshot) []Status {
	// Correlate against this project only: in a monorepo, services in nested
	// projects still belong to this environment.
	g := correlate.Build(correlate.Input{Processes: snap.Processes, Listeners: snap.Listeners, Docker: snap.Docker,
		Projects: []domain.Project{{Root: s.Root}}, Forwarders: docker.Forwarders})
	procs := make(map[int]domain.Process, len(snap.Processes))
	for _, p := range snap.Processes {
		procs[p.PID] = p
	}
	portsSeen, dockerSeen := true, snap.Docker != nil
	for _, r := range snap.Runs {
		if (r.Collector == "ports" || r.Collector == "processes") && r.Status == domain.RunFailed {
			portsSeen = false
		}
	}

	out := make([]Status, len(s.Services))
	var targets []httpcheck.Target
	for i, svc := range s.Services {
		st := Status{Name: svc.Name, Kind: s.Runnable(svc, nil).Kind, Port: svc.Port, URL: svc.URL}
		switch {
		case svc.Once:
			st.State, st.Detail = Task, "runs during forge up"
		case svc.Compose != "" && !dockerSeen:
			st.State, st.Detail = Unknown, "Docker is not reachable"
		case svc.Compose != "":
			composeStatus(&st, s, svc, snap.Docker)
			if st.State == Stopped && svc.Port > 0 {
				if holder := o.holders(svc.Port, snap, g, procs); holder != "" {
					st.State, st.Detail = Conflict, fmt.Sprintf("port %d is held by %s", svc.Port, holder)
				}
			}
		case !portsSeen:
			st.State, st.Detail = Unknown, "processes or ports could not be read"
		default:
			o.processStatus(&st, s, svc, snap, g, procs)
		}
		if svc.URL != "" && st.State == Running {
			targets = append(targets, httpcheck.Target{Name: svc.Name, URL: svc.URL})
		}
		out[i] = st
	}

	if len(targets) > 0 {
		check := o.Check
		if check == nil {
			check = httpcheck.Check
		}
		results, _, _ := check(ctx, targets)
		for _, c := range results {
			for i := range out {
				if out[i].Name == c.Name && !c.Healthy() {
					out[i].State, out[i].Detail = Unhealthy, healthProblem(c)
				}
			}
		}
	}
	return out
}

func healthProblem(c domain.HTTPCheck) string {
	if c.Error != "" {
		return fmt.Sprintf("%s: %s", c.URL, c.Error)
	}
	return fmt.Sprintf("%s answered HTTP %d", c.URL, c.Status)
}

func composeStatus(st *Status, s Spec, svc Service, d *domain.Docker) {
	dir := correlate.Canonical(s.WorkDir(svc))
	st.State = Stopped
	for i := range d.Containers {
		c := &d.Containers[i]
		if c.ComposeService != svc.Compose || c.ComposeWorkingDir == "" || correlate.Canonical(c.ComposeWorkingDir) != dir {
			continue
		}
		if st.Container != nil && c.State != "running" {
			continue // prefer a running container over an old one
		}
		st.Container = c
		switch {
		case c.State != "running":
			st.State, st.Detail = Stopped, fmt.Sprintf("container %s is %s", c.Name, c.State)
		case c.Health != nil && *c.Health != "healthy":
			st.State, st.Detail = Unhealthy, fmt.Sprintf("container %s is %s", c.Name, *c.Health)
		default:
			st.State, st.Detail = Running, "container "+c.Name
		}
	}
}

func (o Observer) processStatus(st *Status, s Spec, svc Service, snap store.Snapshot, g correlate.Graph, procs map[int]domain.Process) {
	if o.Registry != nil {
		if rec, ok := o.Registry.ForRunnable(s.Runnable(svc, nil).ID); ok && rec.StartMS != 0 {
			if p, alive := procs[rec.PID]; alive && p.StartTime.UnixMilli() == rec.StartMS {
				st.Started, st.Log = &rec, rec.Log
			}
		}
	}
	inGroup := func(pid int) bool {
		return st.Started != nil && (pid == st.Started.PID || (o.Group != nil && o.Group(pid) == st.Started.PID))
	}
	if svc.Port == 0 {
		if st.Started != nil {
			st.State, st.Detail = Running, fmt.Sprintf("PID %d", st.Started.PID)
			return
		}
		st.State, st.Detail = Stopped, "not started by Forge (without a port, Forge cannot see it running otherwise)"
		return
	}

	held, seen := false, map[int]bool{}
	elsewhere := map[int]bool{}
	for _, l := range snap.Listeners {
		if l.Protocol != domain.TCP {
			continue
		}
		if l.Port != svc.Port {
			if l.PID != nil && inGroup(*l.PID) {
				elsewhere[l.Port] = true
			}
			continue
		}
		held = true
		if l.PID == nil || seen[*l.PID] {
			continue
		}
		seen[*l.PID] = true
		p, ok := procs[*l.PID]
		if !ok {
			continue
		}
		_, forwarded := g.ListenerContainer[correlate.ListenerKey(l)]
		// A low-confidence link only says the process was started from a
		// shell in the project. That is not enough to claim it, because
		// `forge down` stops what is claimed here.
		link, linked := g.ProcessProject[p.ProcessKey]
		linked = linked && link.Confidence != domain.ConfidenceLow
		if !forwarded && (linked || inGroup(p.PID)) {
			st.Processes = append(st.Processes, p)
		}
	}
	switch {
	case len(st.Processes) > 0:
		st.State, st.Detail = Running, fmt.Sprintf("%s (PID %d)", st.Processes[0].Name, st.Processes[0].PID)
	case held:
		st.State, st.Detail = Conflict, fmt.Sprintf("port %d is held by %s", svc.Port, o.holders(svc.Port, snap, g, procs))
	case st.Started != nil && len(elsewhere) > 0:
		var ps []int
		for p := range elsewhere {
			ps = append(ps, p)
		}
		sort.Ints(ps)
		st.State, st.Detail = Unhealthy, fmt.Sprintf("running (PID %d), but listening on %s instead of %d", st.Started.PID, joinInts(ps), svc.Port)
	case st.Started != nil:
		st.State, st.Detail = Unhealthy, fmt.Sprintf("running (PID %d), but not listening on port %d", st.Started.PID, svc.Port)
	default:
		st.State = Stopped
	}
}

// holders names what listens on port, or returns "" if nothing does.
func (o Observer) holders(port int, snap store.Snapshot, g correlate.Graph, procs map[int]domain.Process) string {
	seen := map[string]bool{}
	var out []string
	for _, l := range snap.Listeners {
		if l.Protocol != domain.TCP || l.Port != port {
			continue
		}
		name := "a process Forge cannot see (it belongs to another user)"
		if c, ok := g.ListenerContainer[correlate.ListenerKey(l)]; ok {
			name = "container " + c.Name
		} else if l.PID != nil {
			name = fmt.Sprintf("PID %d", *l.PID)
			if p, ok := procs[*l.PID]; ok {
				name = fmt.Sprintf("%s (PID %d)", p.Name, p.PID)
			}
		}
		if !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	return strings.Join(out, " and ")
}

func joinInts(ns []int) string {
	s := make([]string, len(ns))
	for i, n := range ns {
		s[i] = fmt.Sprint(n)
	}
	return strings.Join(s, ", ")
}

// AllUp reports whether every long-running service is running and healthy.
func AllUp(sts []Status) bool {
	for _, st := range sts {
		if st.State != Running && st.State != Task {
			return false
		}
	}
	return true
}
