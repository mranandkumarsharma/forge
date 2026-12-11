package store

import (
	"context"
	"fmt"
	"time"
)

// Retention limits how much history Forge keeps.
type Retention struct {
	MaxAge   time.Duration
	MaxBytes int64
}

// RetentionResult reports what ApplyRetention removed.
type RetentionResult struct {
	DeletedSnapshots int   `json:"deleted_snapshots"`
	UsedBytesBefore  int64 `json:"used_bytes_before"`
	UsedBytesAfter   int64 `json:"used_bytes_after"`
}

// ApplyRetention deletes snapshots older than MaxAge, then the oldest
// snapshots until the data fits in MaxBytes, always keeping the newest
// snapshot. Child rows go with their snapshot (ON DELETE CASCADE). Freed
// pages are returned to the filesystem.
func (s *Store) ApplyRetention(ctx context.Context, r Retention, now time.Time) (RetentionResult, error) {
	var res RetentionResult
	var err error
	if res.UsedBytesBefore, err = s.usedBytes(ctx); err != nil {
		return res, err
	}

	cutoff := now.Add(-r.MaxAge).UnixMilli()
	n, err := s.deleteWhere(ctx, `taken_at < ? AND id <> (SELECT MAX(id) FROM snapshots)`, cutoff)
	if err != nil {
		return res, err
	}
	res.DeletedSnapshots += n
	if _, err := s.db.ExecContext(ctx, `DELETE FROM projects WHERE last_seen < ?`, cutoff); err != nil {
		return res, fmt.Errorf("pruning projects: %w", err)
	}

	// Size cap: delete the oldest tenth at a time until under the cap.
	for {
		used, err := s.usedBytes(ctx)
		if err != nil {
			return res, err
		}
		if used <= r.MaxBytes {
			break
		}
		var total int
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM snapshots`).Scan(&total); err != nil {
			return res, err
		}
		if total <= 1 {
			break // never delete the newest snapshot
		}
		batch := max(total/10, 1)
		n, err := s.deleteWhere(ctx, `id IN (SELECT id FROM snapshots WHERE id <> (SELECT MAX(id) FROM snapshots) ORDER BY taken_at LIMIT ?)`, batch)
		if err != nil {
			return res, err
		}
		if n == 0 {
			break
		}
		res.DeletedSnapshots += n
	}

	if res.DeletedSnapshots > 0 {
		if _, err := s.db.ExecContext(ctx, `PRAGMA incremental_vacuum`); err != nil {
			return res, fmt.Errorf("reclaiming space: %w", err)
		}
		if _, err := s.db.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
			return res, fmt.Errorf("checkpointing: %w", err)
		}
	}
	res.UsedBytesAfter, err = s.usedBytes(ctx)
	return res, err
}

func (s *Store) deleteWhere(ctx context.Context, where string, arg any) (int, error) {
	r, err := s.db.ExecContext(ctx, `DELETE FROM snapshots WHERE `+where, arg)
	if err != nil {
		return 0, fmt.Errorf("deleting snapshots: %w", err)
	}
	n, err := r.RowsAffected()
	return int(n), err
}

// usedBytes is the space occupied by live pages (excluding free pages).
func (s *Store) usedBytes(ctx context.Context) (int64, error) {
	var pages, free, size int64
	for q, dst := range map[string]*int64{"PRAGMA page_count": &pages, "PRAGMA freelist_count": &free, "PRAGMA page_size": &size} {
		if err := s.db.QueryRowContext(ctx, q).Scan(dst); err != nil {
			return 0, fmt.Errorf("%s: %w", q, err)
		}
	}
	return (pages - free) * size, nil
}

// enableIncrementalVacuum switches a database to incremental auto-vacuum so
// retention can return freed pages to the filesystem. Changing the mode on an
// existing database requires one VACUUM.
func (s *Store) enableIncrementalVacuum(ctx context.Context) error {
	var mode int
	if err := s.db.QueryRowContext(ctx, `PRAGMA auto_vacuum`).Scan(&mode); err != nil {
		return err
	}
	if mode == 2 { // INCREMENTAL
		return nil
	}
	if _, err := s.db.ExecContext(ctx, `PRAGMA auto_vacuum = INCREMENTAL`); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `VACUUM`)
	return err
}
