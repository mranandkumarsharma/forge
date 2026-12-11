// Package engine orchestrates collection, correlation, and rules. The CLI
// and the live dashboard service both use it, so they always compute the
// same results.
package engine

import (
	"context"
	"fmt"
	"time"

	"github.com/mranandkumarsharma/forge/internal/collectors"
	"github.com/mranandkumarsharma/forge/internal/collectors/docker"
	"github.com/mranandkumarsharma/forge/internal/collectors/filesystem"
	"github.com/mranandkumarsharma/forge/internal/collectors/host"
	"github.com/mranandkumarsharma/forge/internal/collectors/httpcheck"
	"github.com/mranandkumarsharma/forge/internal/collectors/network"
	"github.com/mranandkumarsharma/forge/internal/collectors/process"
	"github.com/mranandkumarsharma/forge/internal/collectors/projects"
	"github.com/mranandkumarsharma/forge/internal/config"
	"github.com/mranandkumarsharma/forge/internal/correlate"
	"github.com/mranandkumarsharma/forge/internal/domain"
	"github.com/mranandkumarsharma/forge/internal/rules"
	"github.com/mranandkumarsharma/forge/internal/store"
)

// CPUSample is the interval between the two CPU readings used for CPU %.
const CPUSample = 500 * time.Millisecond

// Plan selects which collectors run.
type Plan struct {
	Host      bool
	Processes bool
	CPU       bool // sample CPU for processes (adds CPUSample latency)
	Ports     bool
	Mounts    bool
	Dirs      []string
	Docker    bool
	Projects  *projects.Options
	HTTP      []httpcheck.Target
}

// Gather runs the planned collectors concurrently and returns a snapshot.
func Gather(ctx context.Context, command string, p Plan) store.Snapshot {
	snap := store.Snapshot{Command: command, TakenAt: time.Now()}
	var tasks []collectors.Task

	if p.Host {
		c := host.New()
		tasks = append(tasks, collectors.Task{Name: host.Name, Timeout: 3 * time.Second,
			Fn: func(ctx context.Context) (int, []domain.Warning, error) {
				h, w, err := c.Collect(ctx)
				if err != nil {
					return 0, nil, err
				}
				snap.Host = &h
				return 1, w, nil
			}})
	}
	if p.Processes {
		opts := process.Options{}
		if p.CPU {
			opts.CPUSample = CPUSample
		}
		c := process.New(opts)
		tasks = append(tasks, collectors.Task{Name: process.Name, Timeout: 5 * time.Second,
			Fn: func(ctx context.Context) (int, []domain.Warning, error) {
				ps, w, err := c.Collect(ctx)
				snap.Processes = ps
				return len(ps), w, err
			}})
	}
	if p.Ports {
		c := network.New()
		tasks = append(tasks, collectors.Task{Name: network.Name, Timeout: 5 * time.Second,
			Fn: func(ctx context.Context) (int, []domain.Warning, error) {
				ls, w, err := c.Collect(ctx)
				snap.Listeners = ls
				return len(ls), w, err
			}})
	}
	if p.Mounts {
		tasks = append(tasks, collectors.Task{Name: filesystem.MountsName, Timeout: 3 * time.Second,
			Fn: func(ctx context.Context) (int, []domain.Warning, error) {
				fs, w, err := filesystem.Mounts(ctx)
				snap.Filesystems = fs
				return len(fs), w, err
			}})
	}
	if len(p.Dirs) > 0 {
		lim := filesystem.DefaultWalkLimits
		timeout := time.Duration(len(p.Dirs))*lim.Budget + 5*time.Second
		tasks = append(tasks, collectors.Task{Name: filesystem.DirsName, Timeout: timeout,
			Fn: func(ctx context.Context) (int, []domain.Warning, error) {
				ds, w, err := filesystem.MeasureAll(ctx, p.Dirs, lim)
				snap.Dirs = ds
				return len(ds), w, err
			}})
	}
	if p.Docker {
		c := docker.New()
		tasks = append(tasks, collectors.Task{Name: docker.Name, Timeout: 5 * time.Second,
			Fn: func(ctx context.Context) (int, []domain.Warning, error) {
				d, w, err := c.Collect(ctx)
				if err != nil {
					return 0, nil, err
				}
				snap.Docker = &d
				return len(d.Containers), w, nil
			}})
	}
	if p.Projects != nil {
		opts := *p.Projects
		tasks = append(tasks, collectors.Task{Name: projects.Name, Timeout: opts.Budget + 2*time.Second,
			Fn: func(ctx context.Context) (int, []domain.Warning, error) {
				ps, w, err := projects.Discover(ctx, opts)
				snap.Projects = ps
				return len(ps), w, err
			}})
	}

	if len(p.HTTP) > 0 {
		targets := p.HTTP
		tasks = append(tasks, collectors.Task{Name: httpcheck.Name, Timeout: 10 * time.Second,
			Fn: func(ctx context.Context) (int, []domain.Warning, error) {
				cs, w, err := httpcheck.Check(ctx, targets)
				snap.HTTPChecks = cs
				return len(cs), w, err
			}})
	}

	snap.Runs = collectors.NewRunner().Run(ctx, tasks)
	if p.CPU {
		host.HostCPUFromProcesses(snap.Host, snap.Processes)
	}
	return snap
}

// Correlate links the snapshot's entities.
func Correlate(snap store.Snapshot) correlate.Graph {
	return correlate.Build(correlate.Input{
		Processes: snap.Processes, Listeners: snap.Listeners, Docker: snap.Docker,
		Projects: snap.Projects, Forwarders: docker.Forwarders,
	})
}

// Analysis is a full collection with correlation and findings.
type Analysis struct {
	Snap  store.Snapshot
	Graph correlate.Graph
}

// FullPlan collects everything the configuration enables.
func FullPlan(cfg config.Config, cpu bool) Plan {
	var dirs []string
	for _, d := range cfg.MonitoredDirs {
		dirs = append(dirs, d.Path)
	}
	var urls []httpcheck.Target
	for _, e := range cfg.Expectations {
		if e.URL != "" {
			urls = append(urls, httpcheck.Target{Name: e.Name, URL: e.URL})
		}
	}
	return Plan{Host: true, Processes: true, CPU: cpu, Ports: true, Mounts: true, Docker: true,
		Dirs: dirs, Projects: ProjectOptions(cfg), HTTP: urls}
}

// Options tune Analyze.
type Options struct {
	CPU bool // sample CPU (adds CPUSample latency)
	// Reuse, if set, supplies monitored-directory sizes and discovered
	// projects from an earlier snapshot instead of walking the filesystem
	// again. Those walks are the most expensive collections and change
	// slowly, so live views redo them only when saving a snapshot.
	Reuse *store.Snapshot
}

// reusedCollectors are the collectors Options.Reuse replaces.
var reusedCollectors = map[string]bool{filesystem.DirsName: true, projects.Name: true}

// Analyze collects everything, correlates, and evaluates rules. Findings
// and relationships are attached to the snapshot; the caller saves it.
// st provides previous directory measurements; it may be nil.
func Analyze(ctx context.Context, cfg config.Config, st *store.Store, command string, o Options) (Analysis, error) {
	p := FullPlan(cfg, o.CPU)
	monitored := p.Dirs
	if o.Reuse != nil {
		p.Dirs, p.Projects = nil, nil
	}
	snap := Gather(ctx, command, p)
	if o.Reuse != nil {
		snap.Dirs, snap.Projects = o.Reuse.Dirs, o.Reuse.Projects
		// Carry the reused collectors' status so their warnings stay visible.
		for _, r := range o.Reuse.Runs {
			if reusedCollectors[r.Collector] {
				snap.Runs = append(snap.Runs, r)
			}
		}
	}

	prior := map[string]rules.PriorDir{}
	if len(monitored) > 0 && st != nil {
		usage, at, err := st.PriorDirUsage(ctx, monitored, snap.TakenAt)
		if err != nil {
			return Analysis{}, fmt.Errorf("reading previous measurements: %w", err)
		}
		for path, u := range usage {
			prior[path] = rules.PriorDir{Usage: u, TakenAt: at[path]}
		}
	}

	collected := map[string]bool{}
	for _, r := range snap.Runs {
		collected[r.Collector] = r.Status != domain.RunFailed
	}
	g := Correlate(snap)
	snap.Relationships = g.Relationships
	snap.Findings = rules.Evaluate(rules.Input{
		Host: snap.Host, Processes: snap.Processes, Listeners: snap.Listeners, Docker: snap.Docker,
		Filesystems: snap.Filesystems, Dirs: snap.Dirs, PriorDirs: prior, Graph: g,
		Expectations: cfg.Expectations, Monitored: cfg.MonitoredDirs, Collected: collected,
		HTTPChecks: snap.HTTPChecks,
	})
	return Analysis{Snap: snap, Graph: g}, nil
}

// ProjectOptions builds discovery options from configuration.
func ProjectOptions(cfg config.Config) *projects.Options {
	p := cfg.Projects
	return &projects.Options{Roots: p.Roots, MaxDepth: p.MaxDepth, Exclude: p.Exclude, Budget: 5 * time.Second}
}

// Retention converts the configured limits.
func Retention(cfg config.Config) store.Retention {
	r := cfg.Retention
	return store.Retention{MaxAge: time.Duration(r.Days) * 24 * time.Hour, MaxBytes: int64(r.MaxDBSize)}
}

// Failed reports whether every collector in the snapshot failed.
func Failed(snap store.Snapshot) bool {
	for _, r := range snap.Runs {
		if r.Status != domain.RunFailed {
			return false
		}
	}
	return len(snap.Runs) > 0
}
