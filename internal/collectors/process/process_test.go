package process

import (
	"context"
	"errors"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mranandkumarsharma/forge/internal/domain"
)

// fake is a deterministic process table: pid 10 is ours, pid 20 belongs to
// another user, pid 30 exits between listing and sampling.
type fake struct {
	calls int
	psErr error
}

func (f *fake) sources() sources {
	return sources{
		uid: 501,
		list: func() ([]entry, error) {
			return []entry{
				{PID: 20, PPID: 1, UID: 0, Comm: "postgres"},
				{PID: 10, PPID: 1, UID: 501, Comm: "node"},
				{PID: 30, PPID: 1, UID: 501, Comm: "gone"},
			}, nil
		},
		taskInfo: func(pid int) (usage, error) {
			switch pid {
			case 10:
				f.calls++
				// 50ms CPU per call: second sample is 50ms ahead.
				return usage{RSSBytes: 100 << 20, CPUTimeNs: uint64(f.calls) * 50e6}, nil
			case 20:
				return usage{}, syscall.EPERM
			default:
				return usage{}, syscall.ESRCH
			}
		},
		exePath: func(pid int) (string, error) {
			if pid == 10 {
				return "/usr/local/bin/node-with-a-long-name", nil
			}
			return "", syscall.ESRCH
		},
		cwd: func(pid int) (string, error) {
			switch pid {
			case 10:
				return "/Users/me/code/app", nil
			case 20:
				return "", syscall.EPERM
			default:
				return "", syscall.ESRCH
			}
		},
		ps: func(context.Context) (map[int]psUsage, error) {
			if f.psErr != nil {
				return nil, f.psErr
			}
			return map[int]psUsage{20: {RSSBytes: 8 << 20, CPUTimeNs: 0}}, nil
		},
	}
}

func byPID(ps []domain.Process) map[int]domain.Process {
	m := map[int]domain.Process{}
	for _, p := range ps {
		m[p.PID] = p
	}
	return m
}

func TestCollectMergesSources(t *testing.T) {
	f := &fake{}
	c := &Collector{opts: Options{CPUSample: 100 * time.Millisecond}, src: f.sources()}
	procs, warns, err := c.Collect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if procs[0].PID != 10 || len(procs) != 3 {
		t.Fatalf("not sorted by pid or wrong count: %+v", procs)
	}
	m := byPID(procs)

	node := m[10]
	if !node.Own || node.Name != "node-with-a-long-name" || *node.Cwd != "/Users/me/code/app" || *node.RSSBytes != 100<<20 {
		t.Errorf("own process = %+v", node)
	}
	// 50ms CPU over ~100ms wall ≈ 50%.
	if node.CPUPercent == nil || *node.CPUPercent < 30 || *node.CPUPercent > 55 {
		t.Errorf("cpu = %v", node.CPUPercent)
	}

	pg := m[20]
	if pg.Own || pg.Cwd != nil || pg.Name != "postgres" || pg.RSSBytes == nil || *pg.RSSBytes != 8<<20 {
		t.Errorf("other-user process = %+v", pg)
	}
	if pg.CPUPercent == nil || *pg.CPUPercent != 0 {
		t.Errorf("other-user cpu from ps = %v", pg.CPUPercent)
	}

	gone := m[30]
	if gone.RSSBytes != nil || gone.CPUPercent != nil || gone.Cwd != nil {
		t.Errorf("exited process should have unknown fields: %+v", gone)
	}

	if len(warns) != 1 || warns[0].Kind != domain.WarnPermissionDenied || !strings.Contains(warns[0].Message, "1 processes") {
		t.Errorf("warnings = %+v", warns)
	}
}

func TestPSFailureIsWarningNotError(t *testing.T) {
	f := &fake{psErr: errors.New("exec failed")}
	c := &Collector{src: f.sources()}
	procs, warns, err := c.Collect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if byPID(procs)[20].RSSBytes != nil {
		t.Error("rss should be unknown when ps fails")
	}
	if byPID(procs)[10].CPUPercent != nil {
		t.Error("cpu must be nil when sampling is disabled")
	}
	found := false
	for _, w := range warns {
		found = found || w.Kind == domain.WarnUnavailable
	}
	if !found {
		t.Errorf("missing ps warning: %+v", warns)
	}
}

func TestCancelledDuringSample(t *testing.T) {
	f := &fake{}
	c := &Collector{opts: Options{CPUSample: time.Hour}, src: f.sources()}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, _, err := c.Collect(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
}
