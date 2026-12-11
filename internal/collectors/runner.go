// Package collectors runs independent collectors with timeouts, bounded
// concurrency, and failure isolation. Concrete collectors live in subpackages.
package collectors

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"sync"
	"time"

	"github.com/mranandkumarsharma/forge/internal/domain"
)

// Func performs one collection. It stores its typed output in a variable
// owned by the caller (typically via a closure) and reports how many records
// it produced plus any non-fatal warnings.
//
// A Func must honor ctx cancellation: the runner waits for every Func to
// return, so a Func that ignores ctx blocks the whole run.
type Func func(ctx context.Context) (records int, warnings []domain.Warning, err error)

// Task is a named collector invocation.
type Task struct {
	Name    string
	Timeout time.Duration // 0 means Runner.DefaultTimeout
	Fn      Func
}

// Runner executes tasks concurrently.
type Runner struct {
	DefaultTimeout time.Duration // used when Task.Timeout is 0; must be > 0
	MaxConcurrent  int           // must be > 0
	Now            func() time.Time
}

// NewRunner returns a runner with conservative defaults.
func NewRunner() *Runner {
	return &Runner{DefaultTimeout: 5 * time.Second, MaxConcurrent: 4, Now: time.Now}
}

// Run executes every task and returns one CollectorRun per task, in task order.
// A failing, timing-out, or panicking task never affects the others.
func (r *Runner) Run(ctx context.Context, tasks []Task) []domain.CollectorRun {
	runs := make([]domain.CollectorRun, len(tasks))
	sem := make(chan struct{}, r.MaxConcurrent)
	var wg sync.WaitGroup
	for i, t := range tasks {
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				runs[i] = r.failed(t.Name, r.Now(), 0, ctx.Err())
				return
			}
			runs[i] = r.runOne(ctx, t)
		}()
	}
	wg.Wait()
	return runs
}

func (r *Runner) runOne(parent context.Context, t Task) (run domain.CollectorRun) {
	timeout := t.Timeout
	if timeout <= 0 {
		timeout = r.DefaultTimeout
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()

	start := r.Now()
	defer func() {
		if p := recover(); p != nil {
			err := fmt.Errorf("panic: %v\n%s", p, debug.Stack())
			run = r.failed(t.Name, start, time.Since(start), err)
		}
	}()

	n, warnings, err := t.Fn(ctx)
	elapsed := time.Since(start)
	if err == nil && ctx.Err() != nil {
		// The collector returned without error after its deadline: treat
		// its output as incomplete rather than trusting it.
		err = ctx.Err()
	}
	if err != nil {
		return r.failed(t.Name, start, elapsed, err)
	}
	for j := range warnings {
		warnings[j].Collector = t.Name
	}
	status := domain.RunOK
	if len(warnings) > 0 {
		status = domain.RunPartial
	}
	return domain.CollectorRun{
		Collector: t.Name, Status: status, StartedAt: start,
		Duration: elapsed, Records: n, Warnings: warnings,
	}
}

func (r *Runner) failed(name string, start time.Time, d time.Duration, err error) domain.CollectorRun {
	return domain.CollectorRun{
		Collector: name, Status: domain.RunFailed, FailKind: Classify(err),
		Error: err.Error(), StartedAt: start, Duration: d,
	}
}

// Classify maps an error to a warning kind using the domain sentinels.
func Classify(err error) domain.WarningKind {
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return domain.WarnTimeout
	case errors.Is(err, domain.ErrUnsupported):
		return domain.WarnUnsupported
	case errors.Is(err, domain.ErrUnavailable):
		return domain.WarnUnavailable
	case errors.Is(err, domain.ErrPermissionDenied):
		return domain.WarnPermissionDenied
	default:
		return domain.WarnInternal
	}
}
