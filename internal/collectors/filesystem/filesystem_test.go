package filesystem

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/mranandkumarsharma/forge/internal/domain"
)

func TestSelectMounts(t *testing.T) {
	fs := func(mp, typ string, nobrowse bool) mount {
		return mount{Filesystem: domain.Filesystem{MountPoint: mp, Type: typ, TotalBytes: 1}, NoBrowse: nobrowse}
	}
	got := selectMounts([]mount{
		fs("/", "apfs", false),
		fs("/dev", "devfs", true),
		fs("/System/Volumes/VM", "apfs", true),
		fs("/System/Volumes/Data", "apfs", true),
		fs("/System/Volumes/Data/home", "autofs", true),
		fs("/Volumes/External", "exfat", false),
		{Filesystem: domain.Filesystem{MountPoint: "/Volumes/Empty", Type: "apfs"}},
	})
	var mps []string
	for _, f := range got {
		mps = append(mps, f.MountPoint)
	}
	want := []string{"/", "/System/Volumes/Data", "/Volumes/External"}
	if len(mps) != len(want) {
		t.Fatalf("got %v, want %v", mps, want)
	}
	for i := range want {
		if mps[i] != want[i] {
			t.Fatalf("got %v, want %v", mps, want)
		}
	}
}

func writeFile(t *testing.T, p string, n int) {
	t.Helper()
	if err := os.WriteFile(p, make([]byte, n), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestMeasure(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "a", "b"), 0o700)
	writeFile(t, filepath.Join(root, "a", "one"), 100_000)
	writeFile(t, filepath.Join(root, "a", "b", "two"), 200_000)
	// Hard link: counted once.
	os.Link(filepath.Join(root, "a", "one"), filepath.Join(root, "hardlink"))
	// Symlink to a large file outside root: not followed.
	outside := filepath.Join(t.TempDir(), "big")
	writeFile(t, outside, 5_000_000)
	os.Symlink(outside, filepath.Join(root, "link"))

	u, err := Measure(context.Background(), root, DefaultWalkLimits)
	if err != nil {
		t.Fatal(err)
	}
	if !u.Complete || u.Files != 2 {
		t.Errorf("usage = %+v", u)
	}
	if u.AllocatedBytes < 300_000 || u.AllocatedBytes > 1_000_000 {
		t.Errorf("allocated = %d, want ~300KB (hard link once, symlink not followed)", u.AllocatedBytes)
	}
}

func TestMeasureLimits(t *testing.T) {
	root := t.TempDir()
	for i := 0; i < 50; i++ {
		writeFile(t, filepath.Join(root, "f"+string(rune('a'+i%26))+string(rune('a'+i/26))), 10)
	}
	u, err := Measure(context.Background(), root, WalkLimits{MaxEntries: 10, Budget: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	if u.Complete || u.StopReason == "" {
		t.Errorf("expected partial result: %+v", u)
	}
}

func TestMeasureUnreadable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads everything")
	}
	root := t.TempDir()
	locked := filepath.Join(root, "locked")
	os.MkdirAll(locked, 0o700)
	writeFile(t, filepath.Join(locked, "x"), 10)
	os.Chmod(locked, 0)
	defer os.Chmod(locked, 0o700)

	us, warns, err := MeasureAll(context.Background(), []string{root, filepath.Join(root, "missing")}, DefaultWalkLimits)
	if err != nil {
		t.Fatal(err)
	}
	if len(us) != 1 || us[0].Complete || us[0].Unreadable != 1 {
		t.Errorf("usage = %+v", us)
	}
	if len(warns) != 2 {
		t.Errorf("want warnings for unreadable entry and missing dir, got %+v", warns)
	}
}

func TestRealMounts(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip()
	}
	ms, _, err := Mounts(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, m := range ms {
		if m.MountPoint == "/System/Volumes/Data" {
			found = m.TotalBytes > 0 && m.AvailableBytes > 0
		}
	}
	if !found {
		t.Errorf("data volume missing or empty: %+v", ms)
	}
}
