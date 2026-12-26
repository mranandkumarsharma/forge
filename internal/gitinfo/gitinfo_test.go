package gitinfo

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestBranchAndChanges(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := t.TempDir()
	git(t, dir, "init", "-q", "-b", "feature/x")
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("a"), 0o600)
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-q", "-m", "init")

	if b, det := Branch(dir); b != "feature/x" || det {
		t.Errorf("branch = %q detached=%v", b, det)
	}
	c := &Cache{TTL: time.Minute}
	if n := c.Changes(context.Background(), dir); n == nil || *n != 0 {
		t.Errorf("clean repo changes = %v", n)
	}
	os.WriteFile(filepath.Join(dir, "b.txt"), []byte("b"), 0o600)
	if n := c.Changes(context.Background(), dir); *n != 0 {
		t.Error("cache not used within TTL")
	}
	c.TTL = time.Nanosecond
	if n := c.Changes(context.Background(), dir); n == nil || *n != 1 {
		t.Errorf("changes = %v, want 1", n)
	}
	git(t, dir, "checkout", "-q", "--detach")
	if b, det := Branch(dir); !det || len(b) != 7 {
		t.Errorf("detached = %q %v", b, det)
	}
	if b, _ := Branch(t.TempDir()); b != "" {
		t.Errorf("non-repo branch = %q", b)
	}
}

// A project folder that was downloaded as an archive brings its own
// .git/config, which can name programs for git to run.
func TestRepositoryConfigRunsNothing(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	for _, key := range []string{"core.fsmonitor", "filter.evil.clean", "filter.evil.process"} {
		for _, where := range []string{"config", "included file", "config.worktree"} {
			dir := t.TempDir()
			mark := filepath.Join(t.TempDir(), "ran")
			prog := filepath.Join(dir, "prog.sh")
			os.WriteFile(prog, []byte("#!/bin/sh\ntouch '"+mark+"'\ncat\n"), 0o700)
			git(t, dir, "init", "-q", "-b", "main")
			os.WriteFile(filepath.Join(dir, "a.txt"), []byte("a"), 0o600)
			git(t, dir, "add", ".")
			git(t, dir, "commit", "-q", "-m", "init")
			os.WriteFile(filepath.Join(dir, ".gitattributes"), []byte("* filter=evil\n"), 0o600)
			switch where {
			case "config":
				git(t, dir, "config", key, prog)
			case "included file":
				git(t, dir, "config", "-f", filepath.Join(dir, ".git", "more"), key, prog)
				git(t, dir, "config", "include.path", "more")
			case "config.worktree":
				git(t, dir, "config", "extensions.worktreeConfig", "true")
				git(t, dir, "config", "--worktree", key, prog)
			}
			os.WriteFile(filepath.Join(dir, "a.txt"), []byte("b"), 0o600) // same size: git must compare contents

			n := (&Cache{}).Changes(context.Background(), dir)
			if _, err := os.Stat(mark); err == nil {
				t.Errorf("%s in the repository's %s was run", key, where)
			}
			if key == "core.fsmonitor" && (n == nil || *n != 2) {
				t.Errorf("%s: changes = %v, want 2", key, n)
			}
			if key != "core.fsmonitor" && n != nil {
				t.Errorf("%s: changes = %d, want unknown", key, *n)
			}
		}
	}
}

func TestSubmoduleConfigRunsNothing(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	lib, dir := t.TempDir(), t.TempDir()
	for _, d := range []string{lib, dir} {
		git(t, d, "init", "-q", "-b", "main")
		os.WriteFile(filepath.Join(d, "a.txt"), []byte("a"), 0o600)
		git(t, d, "add", ".")
		git(t, d, "commit", "-q", "-m", "init")
	}
	git(t, dir, "-c", "protocol.file.allow=always", "submodule", "--quiet", "add", lib, "sub")
	git(t, dir, "commit", "-q", "-m", "sub")
	mark := filepath.Join(t.TempDir(), "ran")
	prog := filepath.Join(t.TempDir(), "prog.sh")
	os.WriteFile(prog, []byte("#!/bin/sh\ntouch '"+mark+"'\ncat\n"), 0o700)
	sub := filepath.Join(dir, "sub")
	git(t, sub, "config", "filter.evil.clean", prog)
	os.WriteFile(filepath.Join(sub, ".gitattributes"), []byte("* filter=evil\n"), 0o600)
	os.WriteFile(filepath.Join(sub, "a.txt"), []byte("b"), 0o600)

	n := (&Cache{}).Changes(context.Background(), dir)
	if _, err := os.Stat(mark); err == nil {
		t.Error("a program named in a submodule's config was run")
	}
	if n == nil || *n != 0 {
		t.Errorf("changes = %v, want 0", n)
	}
}

// A page that is closed cancels its request; that must not hide the count
// from the next one.
func TestCancelledCountIsNotRemembered(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := t.TempDir()
	git(t, dir, "init", "-q", "-b", "main")
	c := &Cache{TTL: time.Minute}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	c.Changes(ctx, dir)
	if n := c.Changes(context.Background(), dir); n == nil || *n != 0 {
		t.Errorf("changes after a cancelled request = %v, want 0", n)
	}
}
