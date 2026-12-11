package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/mranandkumarsharma/forge/internal/domain"
)

func count(t *testing.T, s *Store, table string) int {
	t.Helper()
	var n int
	if err := s.DB().QueryRow(`SELECT count(*) FROM ` + table).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func sample() Snapshot {
	cpu, rss, avail := 12.5, uint64(1<<20), uint64(8<<30)
	cwd := "/Users/me/code/app"
	pid := 10
	start := time.UnixMilli(1_700_000_000_000)
	return Snapshot{
		Command: "inspect",
		TakenAt: time.Now(),
		Host:    &domain.Host{OSVersion: "15.2", Arch: "arm64", CPUCount: 8, CPUPercent: &cpu, MemTotal: 16 << 30, MemAvailable: &avail},
		Processes: []domain.Process{
			{ProcessKey: domain.ProcessKey{PID: 10, StartTime: start}, Name: "node", Cwd: &cwd, CPUPercent: &cpu, RSSBytes: &rss},
			{ProcessKey: domain.ProcessKey{PID: 1, StartTime: start}, Name: "launchd"}, // all optional fields unknown
		},
		Listeners: []domain.Listener{
			{Protocol: domain.TCP, Family: "ipv4", Address: "127.0.0.1", Port: 3000, PID: &pid, Source: "netstat"},
			{Protocol: domain.TCP, Family: "ipv4", Address: "*", Port: 9000, Source: "netstat"},
		},
		Filesystems: []domain.Filesystem{{MountPoint: "/", Device: "/dev/disk3s1", Type: "apfs", TotalBytes: 100, UsedBytes: 50, AvailableBytes: 50}},
		Dirs:        []domain.DirUsage{{Path: "/tmp/x", AllocatedBytes: 4096, Files: 1, Complete: true}},
		Docker: &domain.Docker{
			Engine:     domain.DockerEngine{Context: "colima", Endpoint: "unix:///x.sock", Kind: "colima", Version: "27"},
			Containers: []domain.Container{{ID: "abc", Name: "web", Image: "nginx", State: "running", Ports: []domain.PortBinding{{HostPort: 8080, ContainerPort: 80, Protocol: domain.TCP}}}},
			Images:     []domain.Image{{ID: "i", SizeBytes: 100}},
		},
		Projects: []domain.Project{{Root: "/Users/me/code/app", Markers: []string{".git", "go.mod"}}},
		Runs: []domain.CollectorRun{
			{Collector: "processes", Status: domain.RunPartial, Warnings: []domain.Warning{{Kind: domain.WarnPermissionDenied, Message: "x"}}},
			{Collector: "docker", Status: domain.RunFailed, FailKind: domain.WarnUnavailable, Error: "no daemon"},
		},
	}
}

func TestSaveSnapshot(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "forge.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	id, err := s.SaveSnapshot(ctx, sample())
	if err != nil {
		t.Fatal(err)
	}
	var complete int
	s.DB().QueryRow(`SELECT complete FROM snapshots WHERE id=?`, id).Scan(&complete)
	if complete != 1 {
		t.Error("snapshot not marked complete")
	}
	for table, want := range map[string]int{
		"process_snapshots": 2, "listening_ports": 2, "host_snapshots": 1,
		"filesystem_snapshots": 1, "dir_usage": 1, "collector_runs": 2,
		"docker_engine_snapshots": 1, "container_snapshots": 1, "projects": 1,
	} {
		if got := count(t, s, table); got != want {
			t.Errorf("%s: %d rows, want %d", table, got, want)
		}
	}
	// Unknown stays NULL, not zero.
	var rss, cwd any
	s.DB().QueryRow(`SELECT rss_bytes, cwd FROM process_snapshots WHERE pid=1`).Scan(&rss, &cwd)
	if rss != nil || cwd != nil {
		t.Errorf("unknown fields stored as %v, %v", rss, cwd)
	}
	// Listener owner start time resolved from the process table.
	var start any
	s.DB().QueryRow(`SELECT process_start FROM listening_ports WHERE port=3000`).Scan(&start)
	if start != int64(1_700_000_000_000) {
		t.Errorf("process_start = %v", start)
	}
}

func TestProjectsUpsert(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "forge.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	snap := sample()
	snap.TakenAt = time.UnixMilli(1000)
	s.SaveSnapshot(ctx, snap)
	snap.TakenAt = time.UnixMilli(2000)
	snap.Projects[0].Markers = []string{".git"}
	if _, err := s.SaveSnapshot(ctx, snap); err != nil {
		t.Fatal(err)
	}
	var first, last int64
	var markers string
	s.DB().QueryRow(`SELECT first_seen, last_seen, markers FROM projects`).Scan(&first, &last, &markers)
	if first != 1000 || last != 2000 || markers != `[".git"]` || count(t, s, "projects") != 1 {
		t.Errorf("first=%d last=%d markers=%s", first, last, markers)
	}
}

func TestSaveSnapshotIsAtomic(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "forge.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	// Cancel mid-write: nothing must remain.
	cctx, cancel := context.WithCancel(ctx)
	snap := sample()
	for i := 0; i < 5000; i++ {
		snap.Processes = append(snap.Processes, domain.Process{ProcessKey: domain.ProcessKey{PID: 1000 + i}, Name: "p"})
	}
	go func() { time.Sleep(time.Millisecond); cancel() }()
	if _, err := s.SaveSnapshot(cctx, snap); err == nil {
		t.Skip("write finished before cancellation; cannot test interruption on this machine")
	}
	if n := count(t, s, "snapshots"); n != 0 {
		t.Errorf("%d snapshots after interrupted save", n)
	}
	if n := count(t, s, "process_snapshots"); n != 0 {
		t.Errorf("%d process rows after interrupted save", n)
	}
}
