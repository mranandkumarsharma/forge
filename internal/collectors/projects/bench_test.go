package projects

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// BenchmarkDiscover walks a tree of ~20,000 directories holding 400 projects.
func BenchmarkDiscover(b *testing.B) {
	root := b.TempDir()
	for i := 0; i < 400; i++ {
		proj := filepath.Join(root, fmt.Sprintf("org%02d", i%20), fmt.Sprintf("p%03d", i))
		os.MkdirAll(proj, 0o700)
		os.WriteFile(filepath.Join(proj, "go.mod"), nil, 0o600)
		for j := 0; j < 50; j++ { // noise directories inside and beside projects
			os.MkdirAll(filepath.Join(root, fmt.Sprintf("org%02d", i%20), fmt.Sprintf("docs%03d", i), fmt.Sprint(j)), 0o700)
		}
	}
	opts := Options{Roots: []string{root}, MaxDepth: 4, Budget: time.Minute, MaxDirs: 1 << 20}
	b.ReportAllocs()
	for b.Loop() {
		ps, _, err := Discover(context.Background(), opts)
		if err != nil || len(ps) != 400 {
			b.Fatalf("found %d, err %v", len(ps), err)
		}
	}
}
