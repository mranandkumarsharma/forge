package store

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"
)

func TestOpenMigratesAndIsIdempotent(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "data", "forge.db")

	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := s.Check(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if h.SchemaVersion != 1 || h.Integrity != "ok" || h.SizeBytes == 0 {
		t.Fatalf("health = %+v", h)
	}
	for _, table := range []string{"snapshots", "collector_runs", "process_snapshots", "listening_ports", "findings"} {
		var n int
		if err := s.DB().QueryRow(`SELECT count(*) FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&n); err != nil || n != 1 {
			t.Errorf("table %s missing (err=%v)", table, err)
		}
	}
	s.Close()

	// Reopen: no migration re-applied.
	s, err = Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var rows int
	s.DB().QueryRow(`SELECT count(*) FROM schema_migrations`).Scan(&rows)
	if rows != 1 {
		t.Fatalf("schema_migrations has %d rows, want 1", rows)
	}
}

func TestFilePermissions(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	path := filepath.Join(dir, "forge.db")
	// Pre-existing loose permissions get tightened.
	os.MkdirAll(dir, 0o700)
	os.WriteFile(path, nil, 0o644)

	s, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Errorf("db mode = %o, want 600", info.Mode().Perm())
	}
	if info, _ := os.Stat(dir); info.Mode().Perm() != 0o700 {
		t.Errorf("dir mode = %o, want 700", info.Mode().Perm())
	}
}

func TestFailedMigrationRollsBack(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "forge.db")
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	bad := fstest.MapFS{
		"0001_init.sql":   {Data: []byte("SELECT 1;")}, // already applied, skipped
		"0002_good.sql":   {Data: []byte("CREATE TABLE t2(x);")},
		"0003_broken.sql": {Data: []byte("CREATE TABLE t3(x); THIS IS NOT SQL;")},
	}
	if err := s.migrate(ctx, bad); err == nil {
		t.Fatal("expected migration error")
	}
	v, _ := s.SchemaVersion(ctx)
	if v != 2 {
		t.Fatalf("version = %d, want 2 (last good migration)", v)
	}
	var n int
	s.DB().QueryRow(`SELECT count(*) FROM sqlite_master WHERE name='t3'`).Scan(&n)
	if n != 0 {
		t.Fatal("partial migration 0003 was not rolled back")
	}
}

func TestRejectsNewerSchema(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "forge.db")
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	s.DB().Exec(`INSERT INTO schema_migrations VALUES (999, 'future', 0)`)
	s.Close()
	if _, err := Open(ctx, path); err == nil {
		t.Fatal("expected error opening database from a newer Forge")
	}
}

func TestBadMigrationNames(t *testing.T) {
	for name, fsys := range map[string]fstest.MapFS{
		"no number": {"init.sql": {}},
		"duplicate": {"0001_a.sql": {}, "0001_b.sql": {}},
	} {
		if _, err := loadMigrations(fsys); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}
