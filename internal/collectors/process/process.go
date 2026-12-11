// Package process collects running processes without root.
//
// Sources (see docs/platform-notes.md):
//   - sysctl kern.proc.all: every process's PID, PPID, UID, name, start time.
//   - proc_pidpath: executable path for every process.
//   - proc_pidinfo: RSS, CPU time, and cwd, for processes the user may inspect.
//   - /bin/ps (setuid root): RSS and CPU time for the remaining processes.
package process

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"syscall"
	"time"

	"github.com/mranandkumarsharma/forge/internal/domain"
)

// Name is the collector's stable name.
const Name = "processes"

// entry is a process from the kernel process table.
type entry struct {
	PID, PPID, UID int
	Comm           string // truncated to 16 bytes by the kernel
	StartTime      time.Time
}

// usage is a point-in-time resource reading.
type usage struct {
	RSSBytes  uint64
	CPUTimeNs uint64
}

// sources abstracts the OS so assembly logic is testable.
type sources struct {
	list     func() ([]entry, error)
	taskInfo func(pid int) (usage, error) // EPERM for other users, ESRCH if exited
	exePath  func(pid int) (string, error)
	cwd      func(pid int) (string, error)
	ps       func(ctx context.Context) (map[int]psUsage, error)
	uid      int
}

// Options controls collection.
type Options struct {
	// CPUSample is the interval between the two CPU readings. Zero skips CPU
	// measurement (faster; CPUPercent is then nil).
	CPUSample time.Duration
}

// Collector gathers processes.
type Collector struct {
	opts Options
	src  sources
}

// New returns a collector using the real OS sources.
func New(opts Options) *Collector { return &Collector{opts: opts, src: osSources()} }

// reading is one sample across all processes.
type reading struct {
	at     time.Time
	usage  map[int]usage
	psErr  error
	denied int // processes needing ps fallback
}

func (c *Collector) sample(ctx context.Context, procs []entry) reading {
	r := reading{at: time.Now(), usage: make(map[int]usage, len(procs))}
	var needPS []int
	for _, p := range procs {
		u, err := c.src.taskInfo(p.PID)
		switch {
		case err == nil:
			r.usage[p.PID] = u
		case errors.Is(err, syscall.EPERM):
			needPS = append(needPS, p.PID)
		}
		// ESRCH: exited since listing; leave usage unknown.
	}
	r.denied = len(needPS)
	if len(needPS) == 0 {
		return r
	}
	rows, err := c.src.ps(ctx)
	if err != nil {
		r.psErr = err
		return r
	}
	for _, pid := range needPS {
		if row, ok := rows[pid]; ok {
			r.usage[pid] = usage(row)
		}
	}
	return r
}

// Collect returns all visible processes sorted by PID.
func (c *Collector) Collect(ctx context.Context) ([]domain.Process, []domain.Warning, error) {
	procs, err := c.src.list()
	if err != nil {
		return nil, nil, fmt.Errorf("listing processes: %w", err)
	}

	first := c.sample(ctx, procs)
	last := first
	if c.opts.CPUSample > 0 {
		t := time.NewTimer(c.opts.CPUSample)
		select {
		case <-ctx.Done():
			t.Stop()
			return nil, nil, ctx.Err()
		case <-t.C:
		}
		last = c.sample(ctx, procs)
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}

	var warnings []domain.Warning
	if last.psErr != nil {
		warnings = append(warnings, domain.Warning{Kind: domain.WarnUnavailable,
			Message: fmt.Sprintf("resource usage unknown for %d processes owned by other users: ps failed: %v", last.denied, last.psErr)})
	}

	out := make([]domain.Process, 0, len(procs))
	cwdHidden := 0
	for _, e := range procs {
		p := domain.Process{
			ProcessKey: domain.ProcessKey{PID: e.PID, StartTime: e.StartTime},
			PPID:       e.PPID, UID: e.UID, Name: e.Comm, Own: e.UID == c.src.uid,
		}
		if exe, err := c.src.exePath(e.PID); err == nil && exe != "" {
			p.ExePath = &exe
			p.Name = filepath.Base(exe) // untruncated, unlike Comm
		}
		if cwd, err := c.src.cwd(e.PID); err == nil {
			p.Cwd = &cwd
		} else if errors.Is(err, syscall.EPERM) {
			cwdHidden++
		}
		if u, ok := last.usage[e.PID]; ok {
			rss := u.RSSBytes
			p.RSSBytes = &rss
		}
		if c.opts.CPUSample > 0 {
			p.CPUPercent = cpuPercent(first, last, e.PID)
		}
		out = append(out, p)
	}
	if cwdHidden > 0 {
		warnings = append(warnings, domain.Warning{Kind: domain.WarnPermissionDenied,
			Message: fmt.Sprintf("working directory not visible for %d processes owned by other users", cwdHidden)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].PID < out[j].PID })
	return out, warnings, nil
}

// cpuPercent is CPU time used between readings as a percentage of one CPU.
func cpuPercent(a, b reading, pid int) *float64 {
	ua, ok1 := a.usage[pid]
	ub, ok2 := b.usage[pid]
	wall := b.at.Sub(a.at)
	if !ok1 || !ok2 || wall <= 0 || ub.CPUTimeNs < ua.CPUTimeNs {
		return nil
	}
	v := float64(ub.CPUTimeNs-ua.CPUTimeNs) / float64(wall.Nanoseconds()) * 100
	return &v
}
