//go:build darwin

package macos

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestOwnProcess(t *testing.T) {
	pid := os.Getpid()
	wd, _ := os.Getwd()

	cwd, err := Cwd(pid)
	if err != nil || cwd != wd {
		t.Errorf("Cwd = %q, %v; want %q", cwd, err, wd)
	}
	exe, err := ExePath(pid)
	self, _ := os.Executable()
	self, _ = filepath.EvalSymlinks(self) // /var -> /private/var
	if err != nil || exe != self {
		t.Errorf("ExePath = %q, %v; want %q", exe, err, self)
	}

	before, err := GetTaskInfo(pid)
	if err != nil {
		t.Fatal(err)
	}
	if before.RSSBytes < 1<<20 {
		t.Errorf("RSS %d bytes is implausibly small", before.RSSBytes)
	}
	// Burn ~100ms CPU; CPU time must grow by roughly that much in nanoseconds,
	// which checks the mach timebase conversion.
	deadline := time.Now().Add(100 * time.Millisecond)
	for time.Now().Before(deadline) {
	}
	after, _ := GetTaskInfo(pid)
	delta := time.Duration(after.CPUTimeNs - before.CPUTimeNs)
	if delta < 50*time.Millisecond || delta > 2*time.Second {
		t.Errorf("CPU time grew %v over a 100ms busy loop", delta)
	}
}

func TestOtherUsersProcessIsPermissionDenied(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root")
	}
	// launchd (pid 1) is owned by root.
	if _, err := Cwd(1); !errors.Is(err, syscall.EPERM) {
		t.Errorf("Cwd(1) err = %v, want EPERM", err)
	}
	if _, err := GetTaskInfo(1); !errors.Is(err, syscall.EPERM) {
		t.Errorf("GetTaskInfo(1) err = %v, want EPERM", err)
	}
	if p, err := ExePath(1); err != nil || p != "/sbin/launchd" {
		t.Errorf("ExePath(1) = %q, %v", p, err)
	}
}

func TestExitedProcess(t *testing.T) {
	if _, err := GetTaskInfo(99999999); !errors.Is(err, syscall.ESRCH) {
		t.Errorf("err = %v, want ESRCH", err)
	}
}

func TestHostCPUTicks(t *testing.T) {
	a, err := HostCPUTicks()
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	b, _ := HostCPUTicks()
	if b.Total() <= a.Total() {
		t.Errorf("ticks did not advance: %+v -> %+v", a, b)
	}
}
