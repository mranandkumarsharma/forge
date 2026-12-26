package api

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mranandkumarsharma/forge/internal/actions"
	"github.com/mranandkumarsharma/forge/internal/cleanup"
	"github.com/mranandkumarsharma/forge/internal/config"
	"github.com/mranandkumarsharma/forge/internal/discover"
	"github.com/mranandkumarsharma/forge/internal/domain"
	"github.com/mranandkumarsharma/forge/internal/engine"
	"github.com/mranandkumarsharma/forge/internal/live"
	"github.com/mranandkumarsharma/forge/internal/runner"
	"github.com/mranandkumarsharma/forge/internal/store"
)

// homeOf builds the home page for one project with one process.
func homeOf(t *testing.T, s *Server, root string, proc domain.Process) ProjectCard {
	t.Helper()
	proc.Cwd = &root
	snap := store.Snapshot{TakenAt: time.Now(), Projects: []domain.Project{{Root: root}}, Processes: []domain.Process{proc}}
	h := s.buildHome(httptest.NewRequest("GET", "/", nil), live.Result{Analysis: engine.Analysis{Snap: snap, Graph: engine.Correlate(snap)}})
	if len(h.Projects) != 1 {
		t.Fatalf("projects = %+v", h.Projects)
	}
	return h.Projects[0]
}

// The system hands out process numbers again. A new program that got the
// number of a server Forge once started is not that server.
func TestReusedPIDIsNotTheStartedProcess(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "Procfile"), []byte("web: ./web\n"), 0o600)
	id := discover.Runnables(root)[0].ID
	dir := t.TempDir()
	logPath := filepath.Join(dir, "web.log")
	os.WriteFile(logPath, []byte("secret of another program\n"), 0o600)
	now := int64(1000)
	r := &runner.Runner{LogDir: dir, Registry: filepath.Join(dir, "started.json"), ProcessStart: func(int) (int64, error) { return now, nil }}
	os.WriteFile(r.Registry, []byte(`[{"pid": 777, "runnable_id": "`+id+`", "log": "`+logPath+`", "start_ms": 1000}]`), 0o600)
	s := &Server{Live: live.New(config.Default(), nil, "dashboard"), Runner: r}

	proc := domain.Process{ProcessKey: domain.ProcessKey{PID: 777, StartTime: time.UnixMilli(now)}, Name: "web"}
	if c := homeOf(t, s, root, proc); c.Runnables[0].RunningPID != 777 {
		t.Errorf("the started process is not shown as running: %+v", c.Runnables)
	}
	if _, ok := r.ForPID(777); !ok {
		t.Error("no log for the started process")
	}
	now = 2000 // the number now belongs to something else
	proc.StartTime = time.UnixMilli(now)
	if c := homeOf(t, s, root, proc); c.Runnables[0].RunningPID != 0 || !c.Runnables[0].HasLog {
		t.Errorf("another program is shown as the started one: %+v", c.Runnables)
	}
	if st, ok := r.ForPID(777); ok {
		t.Errorf("another program was given the log %s", st.Log)
	}
}

// The home page refreshes every two seconds; git must not run each time.
func TestGitIsNotRunOnEveryRefresh(t *testing.T) {
	root, bin := t.TempDir(), t.TempDir()
	os.MkdirAll(filepath.Join(root, ".git"), 0o700)
	os.WriteFile(filepath.Join(root, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o600)
	calls := filepath.Join(bin, "calls")
	os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\necho \"$*\" >> '"+calls+"'\ncase \"$*\" in *--get-regexp*) exit 1;; esac\n"), 0o700)
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	s := &Server{Live: live.New(config.Default(), nil, "dashboard")}
	proc := domain.Process{ProcessKey: domain.ProcessKey{PID: 7, StartTime: time.UnixMilli(1)}, Name: "node"}
	for range 3 {
		if c := homeOf(t, s, root, proc); c.Changes == nil || *c.Changes != 0 {
			t.Fatalf("changes = %v", c.Changes)
		}
	}
	b, _ := os.ReadFile(calls)
	if n := strings.Count(string(b), " status "); n != 1 {
		t.Errorf("git status ran %d times for 3 refreshes", n)
	}
}

// Removing large Docker images or starting an environment can take longer
// than the limit for ordinary answers.
func TestSlowActionStillAnswers(t *testing.T) {
	s, base := startServer(t, func(s *Server) { s.writeTimeout = 200 * time.Millisecond })
	s.Planner = &actions.Planner{Engine: actions.NewEngine(s.Store), Cleanup: func(context.Context, []string) ([]actions.CleanupItem, error) {
		return []actions.CleanupItem{{Describe: "Remove", Verify: func(context.Context) error { return nil },
			Run: func(context.Context) (string, error) {
				time.Sleep(500 * time.Millisecond)
				return "removed slowly", nil
			}}}, nil
	}}
	_, body := post(t, base+"/api/v1/actions/preview", "application/json", actions.Request{Kind: actions.Cleanup})
	var env struct {
		Data actions.Plan `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &env); err != nil {
		t.Fatalf("%v: %s", err, body)
	}
	resp, body := post(t, base+"/api/v1/actions/"+env.Data.ID+"/execute", "application/json", struct{}{})
	if resp.StatusCode != 200 || !strings.Contains(body, "removed slowly") {
		t.Errorf("slow action: %d %s", resp.StatusCode, body)
	}
}

// Measuring many project folders can take longer than an ordinary answer.
func TestSlowScanStillAnswers(t *testing.T) {
	_, base := startServer(t, func(s *Server) {
		s.writeTimeout = 200 * time.Millisecond
		s.Scanner = &cleanup.Scanner{Home: t.TempDir()}
		analyze := s.Live.Analyze
		s.Live.Analyze = func(ctx context.Context, cfg config.Config, st *store.Store, cmd string, o engine.Options) (engine.Analysis, error) {
			time.Sleep(500 * time.Millisecond)
			return analyze(ctx, cfg, st, cmd, o)
		}
	})
	resp, body := post(t, base+"/api/v1/cleanup/scan", "application/json", struct{}{})
	if resp.StatusCode != 200 {
		t.Errorf("slow scan: %d %s", resp.StatusCode, body)
	}
}
