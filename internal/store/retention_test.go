package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/mranandkumarsharma/forge/internal/domain"
)

func bigSnapshot(ts time.Time, n int) Snapshot {
	snap := Snapshot{Command: "inspect", TakenAt: ts}
	for i := 0; i < n; i++ {
		exe := "/Applications/Some Long Application Name.app/Contents/MacOS/binary-with-a-long-name"
		snap.Processes = append(snap.Processes, domain.Process{ProcessKey: domain.ProcessKey{PID: i + 1, StartTime: ts}, Name: "process-name", ExePath: &exe})
		// Every process owns a port, so history keeps all of them.
		pid := i + 1
		snap.Listeners = append(snap.Listeners, domain.Listener{Protocol: domain.TCP, Address: "*", Port: 1024 + i%60000, PID: &pid})
	}
	return snap
}

func TestRetentionByAge(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "forge.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	now := time.Now()
	for _, age := range []time.Duration{30 * 24 * time.Hour, 20 * 24 * time.Hour, time.Hour} {
		snap := bigSnapshot(now.Add(-age), 3)
		snap.Projects = []domain.Project{{Root: "/p" + age.String(), Markers: []string{".git"}}}
		if _, err := s.SaveSnapshot(ctx, snap); err != nil {
			t.Fatal(err)
		}
	}
	res, err := s.ApplyRetention(ctx, Retention{MaxAge: 14 * 24 * time.Hour, MaxBytes: 1 << 30}, now)
	if err != nil {
		t.Fatal(err)
	}
	if res.DeletedSnapshots != 2 || count(t, s, "snapshots") != 1 || count(t, s, "process_snapshots") != 3 || count(t, s, "projects") != 1 {
		t.Fatalf("res=%+v snapshots=%d processes=%d projects=%d", res, count(t, s, "snapshots"), count(t, s, "process_snapshots"), count(t, s, "projects"))
	}
}

func TestRetentionKeepsNewestEvenIfOld(t *testing.T) {
	ctx := context.Background()
	s, _ := Open(ctx, filepath.Join(t.TempDir(), "forge.db"))
	defer s.Close()
	s.SaveSnapshot(ctx, bigSnapshot(time.Now().Add(-100*24*time.Hour), 1))
	s.ApplyRetention(ctx, Retention{MaxAge: 24 * time.Hour, MaxBytes: 1}, time.Now())
	if count(t, s, "snapshots") != 1 {
		t.Fatal("newest snapshot deleted")
	}
}

func TestRetentionBySize(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "forge.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	now := time.Now()
	for i := 0; i < 20; i++ {
		if _, err := s.SaveSnapshot(ctx, bigSnapshot(now.Add(time.Duration(i-20)*time.Minute), 500)); err != nil {
			t.Fatal(err)
		}
	}
	before, _ := s.usedBytes(ctx)
	limit := before / 3
	res, err := s.ApplyRetention(ctx, Retention{MaxAge: 24 * time.Hour, MaxBytes: limit}, now)
	if err != nil {
		t.Fatal(err)
	}
	if res.UsedBytesAfter > limit || res.DeletedSnapshots == 0 {
		t.Fatalf("res=%+v limit=%d", res, limit)
	}
	// The newest snapshots survive; the oldest go.
	var oldest int64
	s.DB().QueryRow(`SELECT MIN(taken_at) FROM snapshots`).Scan(&oldest)
	if oldest <= now.Add(-20*time.Minute).UnixMilli() {
		t.Error("oldest snapshot was kept")
	}
	var mode int
	s.DB().QueryRow(`PRAGMA auto_vacuum`).Scan(&mode)
	if mode != 2 {
		t.Errorf("auto_vacuum = %d, want incremental", mode)
	}
}
