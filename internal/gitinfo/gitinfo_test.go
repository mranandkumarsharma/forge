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
	c.TTL = 0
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
