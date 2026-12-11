package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

// BenchmarkSaveSnapshot saves a realistic inspect snapshot (1,000 processes).
func BenchmarkSaveSnapshot(b *testing.B) {
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(b.TempDir(), "forge.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer s.Close()
	snap := bigSnapshot(time.Now(), 1000)
	b.ReportAllocs()
	for b.Loop() {
		snap.TakenAt = snap.TakenAt.Add(time.Second)
		if _, err := s.SaveSnapshot(ctx, snap); err != nil {
			b.Fatal(err)
		}
	}
	used, _ := s.usedBytes(ctx)
	var n int64
	s.DB().QueryRow(`SELECT COUNT(*) FROM snapshots`).Scan(&n)
	if n > 0 {
		b.ReportMetric(float64(used)/float64(n), "db_bytes/snapshot")
	}
}
