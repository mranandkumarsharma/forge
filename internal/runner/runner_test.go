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

// Two projects can have folders with the same name. Their output must not
// end up in one file, where one would be shown as the other's.
func TestLogsOfSameNamedProjects(t *testing.T) {
	r := newRunner(t)
	a := r.LogPath(discover.Runnable{Project: "/work/shop", Name: "dev"})
	b := r.LogPath(discover.Runnable{Project: "/old/shop", Name: "dev"})
	if a == b {
		t.Errorf("both write to %s", a)
	}
	if a != r.LogPath(discover.Runnable{Project: "/work/shop", Name: "dev"}) {
		t.Error("the path changes between starts")
	}
}

// A command that is started again and again must not fill the disk.
func TestOldOutputIsReplaced(t *testing.T) {
	r := newRunner(t)
	rn := discover.Runnable{ID: "x", Project: t.TempDir(), Name: "task", Kind: discover.KindTask, Argv: []string{"/bin/echo", "new output"}, Display: "echo"}
	path := r.LogPath(rn)
	os.MkdirAll(filepath.Dir(path), 0o700)
	old := strings.Repeat("old output\n", maxLog/10)
	os.WriteFile(path, []byte(old), 0o600)
	for range 2 {
		if _, err := r.Start(context.Background(), rn); err != nil {
			t.Fatal(err)
		}
	}
	b, err := os.ReadFile(path)
	if err != nil || len(b) > 1000 || strings.Count(string(b), "new output") != 2 {
		t.Errorf("log holds %d bytes, err %v", len(b), err)
	}
	if b, _ := os.ReadFile(path + ".old"); string(b) != old {
		t.Errorf("the previous output was not kept (%d bytes)", len(b))
	}
}

// If the list of started processes cannot be read, writing a new one would
// lose the record of what is still running.
func TestUnreadableRegistryIsKept(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root can read everything")
	}
	r := newRunner(t)
	os.MkdirAll(filepath.Dir(r.Registry), 0o700)
	os.WriteFile(r.Registry, []byte(`[{"pid": 1234}]`), 0o600)
	os.Chmod(r.Registry, 0)
	if err := r.record(Started{PID: 5}); err == nil {
		t.Error("no error")
	}
	os.Chmod(r.Registry, 0o600)
	if _, ok := r.ForPID(1234); !ok {
		t.Error("the earlier record was lost")
	}
}

// An empty or relative PATH entry means "the current folder": looking there
// would run a file from the project instead of the real tool.
func TestLookPathSkipsRelativeFolders(t *testing.T) {
	dir, tools := t.TempDir(), t.TempDir()
	for _, d := range []string{dir, tools} {
		os.WriteFile(filepath.Join(d, "forge-test-tool"), []byte("#!/bin/sh\n"), 0o700)
	}
	t.Chdir(dir)
	for _, path := range []string{"", ":" + tools, ".:" + tools, tools + ":"} {
		t.Setenv("PATH", path)
		got, err := LookPath("forge-test-tool")
		if path == "" && err == nil || path != "" && got != filepath.Join(tools, "forge-test-tool") {
			t.Errorf("PATH=%q: found %q, %v", path, got, err)
		}
	}
	t.Setenv("PATH", "")
	for _, kv := range Environ() {
		if strings.HasPrefix(kv, "PATH=:") {
			t.Errorf("Forge added the current folder: %s", kv)
		}
	}
	t.Setenv("PATH", "node_modules/.bin:/usr/bin::/bin")
	for _, kv := range ToolEnviron() {
		if p, ok := strings.CutPrefix(kv, "PATH="); ok && !strings.HasPrefix(p, "/usr/bin:/bin:") {
			t.Errorf("PATH for tools = %q", p)
		}
	}
}
