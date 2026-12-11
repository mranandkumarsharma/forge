package app

import (
	"context"
	"fmt"
	"os/user"
	"strconv"
	"time"

	"github.com/mranandkumarsharma/forge/internal/collectors"
	"github.com/mranandkumarsharma/forge/internal/collectors/docker"
	"github.com/mranandkumarsharma/forge/internal/collectors/filesystem"
	"github.com/mranandkumarsharma/forge/internal/collectors/host"
	"github.com/mranandkumarsharma/forge/internal/collectors/network"
	"github.com/mranandkumarsharma/forge/internal/collectors/process"
	"github.com/mranandkumarsharma/forge/internal/collectors/projects"
	"github.com/mranandkumarsharma/forge/internal/config"
	"github.com/mranandkumarsharma/forge/internal/domain"
	"github.com/mranandkumarsharma/forge/internal/platform"
	"github.com/mranandkumarsharma/forge/internal/store"
)

// cpuSample is the interval between the two CPU readings used for CPU %.
const cpuSample = 500 * time.Millisecond

// plan selects which collectors a command runs.
type plan struct {
	host      bool
	processes bool
	cpu       bool // sample CPU for processes (adds cpuSample latency)
	ports     bool
	mounts    bool
	dirs      []string
	docker    bool
	projects  *projects.Options
}

// gather runs the planned collectors concurrently and returns a snapshot.
func gather(ctx context.Context, command string, p plan) store.Snapshot {
	snap := store.Snapshot{Command: command, TakenAt: time.Now()}
	var tasks []collectors.Task

	if p.host {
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
	if p.processes {
		opts := process.Options{}
		if p.cpu {
			opts.CPUSample = cpuSample
		}
		c := process.New(opts)
		tasks = append(tasks, collectors.Task{Name: process.Name, Timeout: 5 * time.Second,
			Fn: func(ctx context.Context) (int, []domain.Warning, error) {
				ps, w, err := c.Collect(ctx)
				snap.Processes = ps
				return len(ps), w, err
			}})
	}
	if p.ports {
		c := network.New()
		tasks = append(tasks, collectors.Task{Name: network.Name, Timeout: 5 * time.Second,
			Fn: func(ctx context.Context) (int, []domain.Warning, error) {
				ls, w, err := c.Collect(ctx)
				snap.Listeners = ls
				return len(ls), w, err
			}})
	}
	if p.mounts {
		tasks = append(tasks, collectors.Task{Name: filesystem.MountsName, Timeout: 3 * time.Second,
			Fn: func(ctx context.Context) (int, []domain.Warning, error) {
				fs, w, err := filesystem.Mounts(ctx)
				snap.Filesystems = fs
				return len(fs), w, err
			}})
	}
	if len(p.dirs) > 0 {
		lim := filesystem.DefaultWalkLimits
		timeout := time.Duration(len(p.dirs))*lim.Budget + 5*time.Second
		tasks = append(tasks, collectors.Task{Name: filesystem.DirsName, Timeout: timeout,
			Fn: func(ctx context.Context) (int, []domain.Warning, error) {
				ds, w, err := filesystem.MeasureAll(ctx, p.dirs, lim)
				snap.Dirs = ds
				return len(ds), w, err
			}})
	}

	if p.docker {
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
	if p.projects != nil {
		opts := *p.projects
		tasks = append(tasks, collectors.Task{Name: projects.Name, Timeout: opts.Budget + 2*time.Second,
			Fn: func(ctx context.Context) (int, []domain.Warning, error) {
				ps, w, err := projects.Discover(ctx, opts)
				snap.Projects = ps
				return len(ps), w, err
			}})
	}

	snap.Runs = collectors.NewRunner().Run(ctx, tasks)
	if p.cpu {
		host.HostCPUFromProcesses(snap.Host, snap.Processes)
	}
	return snap
}

// session holds what every collecting command needs.
type session struct {
	cfg   config.Config
	store *store.Store
}

// openSession loads configuration (defaults if absent; it is not created
// here) and opens the database.
func openSession(ctx context.Context, env *Env, name string) (*session, bool) {
	paths, err := platform.ResolvePaths()
	if err != nil {
		fmt.Fprintf(env.Stderr, "forge %s: %v\n", name, err)
		return nil, false
	}
	l, err := config.Load(paths.ConfigFile)
	if err != nil {
		fmt.Fprintf(env.Stderr, "forge %s: %v\nRun 'forge doctor' for details.\n", name, err)
		return nil, false
	}
	st, err := store.Open(ctx, paths.Database)
	if err != nil {
		fmt.Fprintf(env.Stderr, "forge %s: opening database: %v\n", name, err)
		return nil, false
	}
	return &session{cfg: l.Config, store: st}, true
}

func (s *session) close() { s.store.Close() }

// projectOptions builds discovery options from configuration.
func (s *session) projectOptions() *projects.Options {
	p := s.cfg.Projects
	return &projects.Options{Roots: p.Roots, MaxDepth: p.MaxDepth, Exclude: p.Exclude, Budget: 5 * time.Second}
}

// save persists the snapshot. Output has already been printed, so a failure
// is reported on stderr and turns the exit code into a failure.
func (s *session) save(ctx context.Context, env *Env, name string, snap store.Snapshot) (int64, bool) {
	id, err := s.store.SaveSnapshot(ctx, snap)
	if err != nil {
		fmt.Fprintf(env.Stderr, "forge %s: snapshot not saved: %v\n", name, err)
		return 0, false
	}
	return id, true
}

// processIndex maps PID to process for joining listeners to owners.
func processIndex(ps []domain.Process) map[int]domain.Process {
	m := make(map[int]domain.Process, len(ps))
	for _, p := range ps {
		m[p.PID] = p
	}
	return m
}

// userNames caches UID lookups. Without cgo, os/user reads /etc/passwd,
// which on macOS lists system accounts but not regular users; those fall
// back to the numeric UID.
type userNames map[int]string

func (u userNames) name(uid int, own bool) string {
	if own {
		return "you"
	}
	if n, ok := u[uid]; ok {
		return n
	}
	n := strconv.Itoa(uid)
	if usr, err := user.LookupId(n); err == nil && usr.Username != "" {
		n = usr.Username
	}
	u[uid] = n
	return n
}
