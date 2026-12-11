package store

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// Two Forge processes (here: two Stores on one file) writing at once must
// both succeed: the busy timeout waits out the other writer's lock.
func TestConcurrentWriters(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "forge.db")
	a, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()

	var wg sync.WaitGroup
	errs := make(chan error, 40)
	for i, s := range []*Store{a, b, a, b} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 10; j++ {
				if _, err := s.SaveSnapshot(ctx, bigSnapshot(time.Now().Add(time.Duration(i*100+j)*time.Millisecond), 200)); err != nil {
					errs <- err
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("concurrent save failed: %v", err)
	}
	if n := count(t, a, "snapshots"); n != 40 {
		t.Errorf("%d snapshots, want 40", n)
	}
}

// A full disk fails the save cleanly: no partial snapshot, database intact.
func TestDiskFull(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "forge.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.SaveSnapshot(ctx, bigSnapshot(time.Now(), 10)); err != nil {
		t.Fatal(err)
	}
	var pages int
	s.DB().QueryRow(`PRAGMA page_count`).Scan(&pages)
	// SQLite reports SQLITE_FULL when the page limit is reached, exactly as
	// when the filesystem runs out of space.
	if _, err := s.DB().Exec(`PRAGMA max_page_count = ` + strconv.Itoa(pages+2)); err != nil {
		t.Fatal(err)
	}
	_, err = s.SaveSnapshot(ctx, bigSnapshot(time.Now(), 5000))
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "full") {
		t.Fatalf("expected a database-full error, got %v", err)
	}
	if n := count(t, s, "snapshots"); n != 1 {
		t.Errorf("%d snapshots after failed save, want 1", n)
	}
	h, err := s.Check(ctx)
	if err != nil || h.Integrity != "ok" {
		t.Fatalf("integrity after disk full: %+v %v", h, err)
	}
}

// A corrupted database file is reported clearly, not silently replaced.
func TestCorruptDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "forge.db")
	junk := make([]byte, 8192)
	for i := range junk {
		junk[i] = byte(i * 7)
	}
	os.WriteFile(path, junk, 0o600)
	_, err := Open(context.Background(), path)
	if err == nil {
		t.Fatal("opened a corrupt database")
	}
	if b, _ := os.ReadFile(path); len(b) != len(junk) {
		t.Error("corrupt database was modified; the user may want to inspect it")
	}
}
