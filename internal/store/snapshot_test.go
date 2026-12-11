package store

import (
	"context"
	"errors"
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

func TestFindingRoundTrip(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "forge.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	f := domain.Finding{ID: "r.x:abc123", RuleID: "r.x", Severity: domain.SeverityWarning, Title: "t", Explanation: "e",
		Subject:  domain.EntityRef{Kind: domain.EntityPort, Key: "tcp:3000", Label: "web"},
		Evidence: []domain.Evidence{{Label: "l", Value: "v", Source: "ports"}}, Confidence: domain.ConfidenceHigh, NextStep: "n"}
	for i, ts := range []int64{1000, 2000} {
		snap := Snapshot{Command: "health", TakenAt: time.UnixMilli(ts), Findings: []domain.Finding{f},
			Relationships: []domain.Relationship{{From: domain.EntityRef{Kind: "process", Key: "1@1"}, To: domain.EntityRef{Kind: "project", Key: "/p"}, Relation: "in_project", Confidence: "medium", Evidence: []string{"cwd"}}}}
		if i == 1 {
			snap.Findings[0].Title = "newer"
		}
		if _, err := s.SaveSnapshot(ctx, snap); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.LatestFinding(ctx, f.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "newer" || got.Occurrences != 2 || got.FirstSeen.UnixMilli() != 1000 || got.TakenAt.UnixMilli() != 2000 ||
		got.Subject.Key != "tcp:3000" || got.Evidence[0].Source != "ports" {
		t.Errorf("got %+v", got)
	}
	if _, err := s.LatestFinding(ctx, "nope:000000"); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing finding: err = %v", err)
	}
	if count(t, s, "relationships") != 2 {
		t.Error("relationships not saved")
	}
}

func TestPriorDirUsage(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "forge.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	save := func(ts int64, size uint64, complete bool) {
		s.SaveSnapshot(ctx, Snapshot{Command: "disk", TakenAt: time.UnixMilli(ts), Dirs: []domain.DirUsage{{Path: "/c", AllocatedBytes: size, Complete: complete}}})
	}
	save(1000, 10, true)
	save(2000, 99, false) // incomplete: ignored
	save(3000, 30, true)  // not before cutoff
	u, at, err := s.PriorDirUsage(ctx, []string{"/c", "/missing"}, time.UnixMilli(2500))
	if err != nil || u["/c"].AllocatedBytes != 10 || at["/c"].UnixMilli() != 1000 || len(u) != 1 {
		t.Fatalf("u=%v at=%v err=%v", u, at, err)
	}
}

func TestHistoryKeepsOnlyRelevantProcesses(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "forge.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	snap := Snapshot{Command: "inspect", TakenAt: time.Now()}
	for i := 1; i <= 300; i++ {
		cpu, rss := float64(i%7), uint64(i)
		snap.Processes = append(snap.Processes, domain.Process{ProcessKey: domain.ProcessKey{PID: i, StartTime: time.UnixMilli(int64(i))}, Name: "p", CPUPercent: &cpu, RSSBytes: &rss})
	}
	owner := 5
	snap.Listeners = []domain.Listener{{Protocol: domain.TCP, Address: "*", Port: 80, PID: &owner}}
	snap.Relationships = []domain.Relationship{{From: domain.EntityRef{Kind: domain.EntityProcess, Key: "7@7"}, To: domain.EntityRef{Kind: domain.EntityProject, Key: "/p"}, Relation: "in_project"}}
	id, err := s.SaveSnapshot(ctx, snap)
	if err != nil {
		t.Fatal(err)
	}
	has := func(pid int) bool {
		var n int
		s.DB().QueryRow(`SELECT COUNT(*) FROM process_snapshots WHERE snapshot_id = ? AND pid = ?`, id, pid).Scan(&n)
		return n == 1
	}
	if !has(5) || !has(7) || !has(300) {
		t.Error("port owner, project member, or top memory user not kept")
	}
	var stored, total int
	s.DB().QueryRow(`SELECT COUNT(*) FROM process_snapshots WHERE snapshot_id = ?`, id).Scan(&stored)
	s.DB().QueryRow(`SELECT process_count FROM snapshots WHERE id = ?`, id).Scan(&total)
	if stored > 2+2*TopProcesses || stored < TopProcesses || total != 300 {
		t.Errorf("stored %d processes, count %d", stored, total)
	}
	sr, _ := s.Series(ctx, "processes", snap.TakenAt.Add(-time.Minute), snap.TakenAt.Add(time.Minute), 0)
	if len(sr.Points) != 1 || sr.Points[0].V != 300 {
		t.Errorf("process count series = %+v", sr.Points)
	}
}
