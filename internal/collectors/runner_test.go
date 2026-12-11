package collectors

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mranandkumarsharma/forge/internal/domain"
)

func TestRunIsolatesFailures(t *testing.T) {
	r := NewRunner()
	r.DefaultTimeout = 200 * time.Millisecond
	var okOutput []string

	runs := r.Run(context.Background(), []Task{
		{Name: "ok", Fn: func(ctx context.Context) (int, []domain.Warning, error) {
			okOutput = []string{"a", "b"}
			return len(okOutput), nil, nil
		}},
		{Name: "partial", Fn: func(ctx context.Context) (int, []domain.Warning, error) {
			return 1, []domain.Warning{{Kind: domain.WarnPermissionDenied, Message: "cwd hidden"}}, nil
		}},
		{Name: "perm", Fn: func(ctx context.Context) (int, []domain.Warning, error) {
			return 0, nil, fmt.Errorf("reading socket table: %w", domain.ErrPermissionDenied)
		}},
		{Name: "slow", Fn: func(ctx context.Context) (int, []domain.Warning, error) {
			<-ctx.Done()
			return 0, nil, ctx.Err()
		}},
		{Name: "panics", Fn: func(ctx context.Context) (int, []domain.Warning, error) {
			panic("boom")
		}},
		{Name: "late-success", Timeout: 20 * time.Millisecond, Fn: func(ctx context.Context) (int, []domain.Warning, error) {
			<-ctx.Done()
			return 3, nil, nil // ignores that the deadline passed
		}},
	})

	want := []struct {
		name   string
		status domain.RunStatus
		kind   domain.WarningKind
	}{
		{"ok", domain.RunOK, ""},
		{"partial", domain.RunPartial, ""},
		{"perm", domain.RunFailed, domain.WarnPermissionDenied},
		{"slow", domain.RunFailed, domain.WarnTimeout},
		{"panics", domain.RunFailed, domain.WarnInternal},
		{"late-success", domain.RunFailed, domain.WarnTimeout},
	}
	for i, w := range want {
		got := runs[i]
		if got.Collector != w.name || got.Status != w.status || got.FailKind != w.kind {
			t.Errorf("run %d = {%s %s %s}, want {%s %s %s}", i, got.Collector, got.Status, got.FailKind, w.name, w.status, w.kind)
		}
	}
	if runs[0].Records != 2 || len(okOutput) != 2 {
		t.Errorf("ok collector output lost: records=%d output=%v", runs[0].Records, okOutput)
	}
	if runs[1].Warnings[0].Collector != "partial" {
		t.Errorf("warning not attributed to its collector: %+v", runs[1].Warnings[0])
	}
}

func TestRunBoundsConcurrency(t *testing.T) {
	r := NewRunner()
	r.MaxConcurrent = 2
	var active, peak atomic.Int32
	tasks := make([]Task, 8)
	for i := range tasks {
		tasks[i] = Task{Name: fmt.Sprint(i), Fn: func(ctx context.Context) (int, []domain.Warning, error) {
			n := active.Add(1)
			for {
				p := peak.Load()
				if n <= p || peak.CompareAndSwap(p, n) {
					break
				}
			}
			time.Sleep(10 * time.Millisecond)
			active.Add(-1)
			return 0, nil, nil
		}}
	}
	r.Run(context.Background(), tasks)
	if peak.Load() > 2 {
		t.Fatalf("peak concurrency %d exceeds limit 2", peak.Load())
	}
}

func TestRunParentCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	runs := NewRunner().Run(ctx, []Task{{Name: "x", Fn: func(ctx context.Context) (int, []domain.Warning, error) {
		return 0, nil, ctx.Err()
	}}})
	if runs[0].Status != domain.RunFailed || runs[0].FailKind != domain.WarnTimeout {
		t.Fatalf("got %+v", runs[0])
	}
}

func TestClassify(t *testing.T) {
	if k := Classify(fmt.Errorf("docker: %w", domain.ErrUnavailable)); k != domain.WarnUnavailable {
		t.Errorf("got %s", k)
	}
	if k := Classify(errors.New("weird")); k != domain.WarnInternal {
		t.Errorf("got %s", k)
	}
}
