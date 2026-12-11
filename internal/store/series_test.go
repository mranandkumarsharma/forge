package store

import (
	"context"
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
