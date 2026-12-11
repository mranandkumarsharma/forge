package runner

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mranandkumarsharma/forge/internal/discover"
)

func newRunner(t *testing.T) *Runner {
	dir := t.TempDir()
	return &Runner{LogDir: filepath.Join(dir, "logs"), Registry: filepath.Join(dir, "started.json"), Settle: 500 * time.Millisecond}
}

func TestStartDetachedProcess(t *testing.T) {
	r := newRunner(t)
	proj := t.TempDir()
	rn := discover.Runnable{ID: "abc", Project: proj, Name: "dev", Kind: "process",
		Argv: []string{"/bin/sh", "-c", "pwd; printf '\\033[32mready\\033[0m\\n'; sleep 30"}, Display: "dev"}
	st, err := r.Start(context.Background(), rn)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.Kill(st.PID, syscall.SIGKILL)
	if st.PID <= 0 {
		t.Fatalf("started = %+v", st)
	}
	// Own session: not in Forge's process group.
	if pgid, _ := syscall.Getpgid(st.PID); pgid == syscall.Getpgrp() {
		t.Error("process shares Forge's process group")
	}
	log := Tail(st.Log, 4096)
	real, _ := filepath.EvalSymlinks(proj)
	if !strings.Contains(log, real) || !strings.Contains(log, "ready") || strings.Contains(log, "\x1b") {
		t.Errorf("log = %q", log)
	}
	if got, ok := r.ForPID(st.PID); !ok || got.RunnableID != "abc" {
		t.Errorf("registry lookup = %+v %v", got, ok)
	}
	if got, ok := r.ForRunnable("abc"); !ok || got.PID != st.PID {
		t.Errorf("by runnable = %+v %v", got, ok)
	}
}

func TestStartThatExitsImmediately(t *testing.T) {
	r := newRunner(t)
	rn := discover.Runnable{ID: "x", Project: t.TempDir(), Name: "dev", Kind: "process", Argv: []string{"/bin/sh", "-c", "echo missing module; exit 3"}, Display: "dev"}
	_, err := r.Start(context.Background(), rn)
	if err == nil || !strings.Contains(err.Error(), "exited right away") || !strings.Contains(err.Error(), "missing module") {
		t.Fatalf("err = %v", err)
	}
}

func TestMissingCommand(t *testing.T) {
	r := newRunner(t)
	rn := discover.Runnable{Project: t.TempDir(), Name: "dev", Kind: "process", Argv: []string{"no-such-tool-xyz", "run"}}
	if _, err := r.Start(context.Background(), rn); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("err = %v", err)
	}
}

func TestTailStartsAtLineBoundary(t *testing.T) {
	p := filepath.Join(t.TempDir(), "x.log")
	os.WriteFile(p, []byte(strings.Repeat("aaaaaaaaa\n", 100)+"last line\n"), 0o600)
	tail := Tail(p, 25)
	if !strings.HasPrefix(tail, "aaaaaaaaa\n") || !strings.HasSuffix(tail, "last line\n") {
		t.Errorf("tail = %q", tail)
	}
}
