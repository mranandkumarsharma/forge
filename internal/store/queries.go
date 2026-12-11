package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/mranandkumarsharma/forge/internal/domain"
)

// ErrNotFound means no matching record exists.
var ErrNotFound = errors.New("not found")

// StoredFinding is a finding with the snapshot it was recorded in.
type StoredFinding struct {
	domain.Finding
	SnapshotID int64     `json:"snapshot_id"`
	TakenAt    time.Time `json:"taken_at"`
	Command    string    `json:"command"`
	// LastSeen and FirstSeen span every snapshot that recorded this ID.
	FirstSeen   time.Time `json:"first_seen"`
	Occurrences int       `json:"occurrences"`
}

// LatestFinding returns the most recent occurrence of findingID.
func (s *Store) LatestFinding(ctx context.Context, findingID string) (StoredFinding, error) {
	var f StoredFinding
	var sev, conf, evidence, subject string
	var taken int64
	err := s.db.QueryRowContext(ctx, `
		SELECT f.rule_id, f.severity, f.title, f.explanation, f.evidence, f.confidence, f.next_step, f.subject,
		       f.snapshot_id, s.taken_at, s.command
		FROM findings f JOIN snapshots s ON s.id = f.snapshot_id
		WHERE f.finding_id = ? AND s.complete = 1
		ORDER BY s.taken_at DESC, f.id DESC LIMIT 1`, findingID).
		Scan(&f.RuleID, &sev, &f.Title, &f.Explanation, &evidence, &conf, &f.NextStep, &subject, &f.SnapshotID, &taken, &f.Command)
	if errors.Is(err, sql.ErrNoRows) {
		return f, fmt.Errorf("finding %s: %w", findingID, ErrNotFound)
	}
	if err != nil {
		return f, err
	}
	f.ID, f.Severity, f.Confidence, f.TakenAt = findingID, domain.Severity(sev), domain.Confidence(conf), time.UnixMilli(taken)
	if err := json.Unmarshal([]byte(evidence), &f.Evidence); err != nil {
		return f, fmt.Errorf("finding %s: corrupt evidence: %w", findingID, err)
	}
	if err := json.Unmarshal([]byte(subject), &f.Subject); err != nil {
		return f, fmt.Errorf("finding %s: corrupt subject: %w", findingID, err)
	}
	var first int64
	if err := s.db.QueryRowContext(ctx, `
		SELECT MIN(s.taken_at), COUNT(*) FROM findings f JOIN snapshots s ON s.id = f.snapshot_id
		WHERE f.finding_id = ? AND s.complete = 1`, findingID).Scan(&first, &f.Occurrences); err != nil {
		return f, err
	}
	f.FirstSeen = time.UnixMilli(first)
	return f, nil
}

// PriorDirUsage returns, for each path, the most recent complete
// measurement taken before `before`.
func (s *Store) PriorDirUsage(ctx context.Context, paths []string, before time.Time) (map[string]domain.DirUsage, map[string]time.Time, error) {
	usage := map[string]domain.DirUsage{}
	at := map[string]time.Time{}
	for _, p := range paths {
		var d domain.DirUsage
		var taken int64
		err := s.db.QueryRowContext(ctx, `
			SELECT d.allocated_bytes, d.files, s.taken_at FROM dir_usage d JOIN snapshots s ON s.id = d.snapshot_id
			WHERE d.path = ? AND d.complete = 1 AND s.complete = 1 AND s.taken_at < ?
			ORDER BY s.taken_at DESC LIMIT 1`, p, before.UnixMilli()).Scan(&d.AllocatedBytes, &d.Files, &taken)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		d.Path, d.Complete = p, true
		usage[p], at[p] = d, time.UnixMilli(taken)
	}
	return usage, at, nil
}

// ResolveFindingID expands a short ID (the hash after the colon) to a full
// finding ID. A full ID is returned unchanged if it exists.
func (s *Store) ResolveFindingID(ctx context.Context, id string) (string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT finding_id FROM findings WHERE finding_id = ? OR finding_id LIKE ? LIMIT 5`,
		id, "%:"+escapeLike(id))
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var f string
		if err := rows.Scan(&f); err != nil {
			return "", err
		}
		ids = append(ids, f)
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	switch len(ids) {
	case 0:
		return "", fmt.Errorf("finding %s: %w", id, ErrNotFound)
	case 1:
		return ids[0], nil
	}
	for _, f := range ids {
		if f == id {
			return f, nil
		}
	}
	return "", fmt.Errorf("finding %s is ambiguous: matches %v", id, ids)
}

func escapeLike(s string) string {
	r := make([]rune, 0, len(s))
	for _, c := range s {
		if c == '%' || c == '_' {
			continue // IDs never contain these; drop rather than escape
		}
		r = append(r, c)
	}
	return string(r)
}
