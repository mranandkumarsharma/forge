package store

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/mranandkumarsharma/forge/internal/domain"
)

func TestSeries(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "forge.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	base := time.Now().Add(-time.Hour)
	for i := 0; i < 10; i++ {
		cpu := float64(i * 10)
		cmd := "inspect"
		var fs []domain.Finding
		if i%2 == 0 {
			cmd = "health"
			fs = []domain.Finding{{ID: "a:1", Severity: "warning"}, {ID: "b:1", Severity: "info"}}
		}
		s.SaveSnapshot(ctx, Snapshot{Command: cmd, TakenAt: base.Add(time.Duration(i) * time.Minute),
			Host: &domain.Host{OSVersion: "x", Arch: "a", CPUCount: 1, MemTotal: 1, CPUPercent: &cpu}, Findings: fs})
	}
	sr, err := s.Series(ctx, "cpu", base, base.Add(time.Hour), 0)
	if err != nil || len(sr.Points) != 10 || sr.Points[9].V != 90 || sr.Unit != "percent" {
		t.Fatalf("cpu: %+v %v", sr, err)
	}
	// Only rule-evaluating snapshots count, and info findings are excluded.
	sr, _ = s.Series(ctx, "findings", base, base.Add(time.Hour), 0)
	if len(sr.Points) != 5 || sr.Points[0].V != 1 {
		t.Fatalf("findings: %+v", sr)
	}
	sr, _ = s.Series(ctx, "cpu", base, base.Add(10*time.Minute), 2)
	if !sr.Bucketed || len(sr.Points) != 2 || sr.Points[0].V != 20 || sr.Points[1].V != 70 {
		t.Fatalf("bucketed: %+v", sr)
	}
	if _, err := s.Series(ctx, "nope", base, base, 0); err == nil {
		t.Fatal("unknown metric accepted")
	}
}

func TestProjectUsage(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "forge.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	base := time.Now().Add(-time.Hour)
	for i := 0; i < 3; i++ {
		c1, c2 := float64(10*i), 5.0
		r1, r2 := uint64(100<<20), uint64(50<<20)
		p := func(pid int, c *float64, r *uint64) domain.Process {
			return domain.Process{ProcessKey: domain.ProcessKey{PID: pid, StartTime: time.UnixMilli(int64(pid))}, CPUPercent: c, RSSBytes: r}
		}
		in := func(pid int) domain.Relationship {
			return domain.Relationship{From: domain.EntityRef{Kind: domain.EntityProcess, Key: fmt.Sprintf("%d@%d", pid, pid)}, To: domain.EntityRef{Kind: domain.EntityProject, Key: "/u/shop"}, Relation: "in_project"}
		}
		snap := Snapshot{Command: "health", TakenAt: base.Add(time.Duration(i) * time.Minute),
			Processes: []domain.Process{p(10, &c1, &r1), p(11, &c2, &r2), p(12, &c2, &r2)}, Relationships: []domain.Relationship{in(10), in(11)}}
		if _, err := s.SaveSnapshot(ctx, snap); err != nil {
			t.Fatal(err)
		}
	}
	cpu, err := s.ProjectSeries(ctx, "/u/shop", "cpu", base.Add(-time.Minute), base.Add(time.Hour), 0)
	if err != nil || len(cpu.Points) != 3 || cpu.Points[2].V != 25 {
		t.Fatalf("cpu = %+v %v", cpu, err)
	}
	mem, _ := s.ProjectSeries(ctx, "/u/shop", "memory", base.Add(-time.Minute), base.Add(time.Hour), 0)
	if len(mem.Points) != 3 || mem.Points[0].V != float64(150<<20) || mem.Unit != "bytes" {
		t.Fatalf("memory = %+v", mem)
	}
	if _, err := s.ProjectSeries(ctx, "/u/shop", "disk", base, base, 0); err == nil {
		t.Error("unknown kind accepted")
	}
}
