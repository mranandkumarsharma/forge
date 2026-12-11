package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"time"
)

// SnapshotInfo identifies a snapshot.
type SnapshotInfo struct {
	ID      int64     `json:"id"`
	TakenAt time.Time `json:"taken_at"`
	Command string    `json:"command"`
}

// Change is one difference between the start and end of a window.
type Change struct {
	Kind   string `json:"kind"` // added | removed | changed
	Entity string `json:"entity"`
	Before string `json:"before,omitempty"`
	After  string `json:"after,omitempty"`
}

// Comparison is a before/after diff of one kind of data. From and To are
// nil when the window holds fewer than two snapshots with that data.
type Comparison struct {
	From    *SnapshotInfo `json:"from"`
	To      *SnapshotInfo `json:"to"`
	Changes []Change      `json:"changes"`
}

// Measure is a numeric value at the start and end of a window.
type Measure struct {
	Name   string        `json:"name"`
	From   *SnapshotInfo `json:"from"`
	To     *SnapshotInfo `json:"to"`
	Before int64         `json:"before"`
	After  int64         `json:"after"`
}

// History summarizes a time window.
type History struct {
	Since      time.Time      `json:"since"`
	Until      time.Time      `json:"until"`
	Snapshots  []SnapshotInfo `json:"snapshots"`
	LargestGap time.Duration  `json:"largest_gap_ns"` // includes the edges of the window
	Containers Comparison     `json:"containers"`
	Ports      Comparison     `json:"ports"`
	Findings   Comparison     `json:"findings"`
	Measures   []Measure      `json:"measures"`
}

// History compares the first and last snapshots in [since, until] for each
// kind of data. Nothing is interpolated: with sparse snapshots, changes
// between them are invisible, and LargestGap says how sparse.
func (s *Store) History(ctx context.Context, since, until time.Time) (History, error) {
	h := History{Since: since, Until: until, Snapshots: []SnapshotInfo{}}
	rows, err := s.db.QueryContext(ctx, `SELECT id, taken_at, command FROM snapshots
		WHERE complete = 1 AND taken_at BETWEEN ? AND ? ORDER BY taken_at`, since.UnixMilli(), until.UnixMilli())
	if err != nil {
		return h, err
	}
	for rows.Next() {
		var si SnapshotInfo
		var ts int64
		if err := rows.Scan(&si.ID, &ts, &si.Command); err != nil {
			rows.Close()
			return h, err
		}
		si.TakenAt = time.UnixMilli(ts)
		h.Snapshots = append(h.Snapshots, si)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return h, err
	}
	prev := since
	for _, si := range h.Snapshots {
		h.LargestGap = max(h.LargestGap, si.TakenAt.Sub(prev))
		prev = si.TakenAt
	}
	h.LargestGap = max(h.LargestGap, until.Sub(prev))

	if h.Containers, err = s.compare(ctx, since, until,
		`SELECT snapshot_id FROM docker_engine_snapshots`,
		`SELECT name, state || COALESCE(' (' || health || ')', '') FROM container_snapshots WHERE snapshot_id = ?`); err != nil {
		return h, fmt.Errorf("containers: %w", err)
	}
	if h.Ports, err = s.compare(ctx, since, until,
		`SELECT snapshot_id FROM collector_runs WHERE collector = 'ports' AND status <> 'failed'`,
		`SELECT l.protocol || ' ' || l.address || ':' || l.port,
		        COALESCE(p.name || ' (pid ' || l.pid || ')', CASE WHEN l.pid IS NULL THEN 'owner unknown' ELSE 'pid ' || l.pid END)
		 FROM listening_ports l
		 LEFT JOIN process_snapshots p ON p.snapshot_id = l.snapshot_id AND p.pid = l.pid AND p.start_time = l.process_start
		 WHERE l.snapshot_id = ? AND l.protocol = 'tcp'`); err != nil {
		return h, fmt.Errorf("ports: %w", err)
	}
	if h.Findings, err = s.compare(ctx, since, until,
		`SELECT id FROM snapshots WHERE command = 'health'`,
		`SELECT finding_id, severity || ': ' || title FROM findings WHERE snapshot_id = ?`); err != nil {
		return h, fmt.Errorf("findings: %w", err)
	}

	specs := []measureSpec{
		{name: "memory available",
			ids:   `SELECT snapshot_id FROM host_snapshots WHERE mem_available IS NOT NULL`,
			value: `SELECT mem_available FROM host_snapshots WHERE snapshot_id = ?`},
		{name: "data volume free",
			ids:   `SELECT snapshot_id FROM filesystem_snapshots WHERE mount_point = '/System/Volumes/Data'`,
			value: `SELECT available_bytes FROM filesystem_snapshots WHERE mount_point = '/System/Volumes/Data' AND snapshot_id = ?`},
	}
	paths, err := s.strings(ctx, `SELECT DISTINCT d.path FROM dir_usage d JOIN snapshots s ON s.id = d.snapshot_id
		WHERE d.complete = 1 AND s.taken_at BETWEEN ? AND ? ORDER BY d.path`, since.UnixMilli(), until.UnixMilli())
	if err != nil {
		return h, err
	}
	for _, p := range paths {
		specs = append(specs, measureSpec{name: "size of " + p,
			ids:   `SELECT snapshot_id FROM dir_usage WHERE complete = 1 AND path = ?`,
			value: `SELECT allocated_bytes FROM dir_usage WHERE complete = 1 AND path = ? AND snapshot_id = ?`,
			args:  []any{p}})
	}
	for _, m := range specs {
		mv, ok, err := s.measure(ctx, since, until, m)
		if err != nil {
			return h, err
		}
		if ok {
			h.Measures = append(h.Measures, mv)
		}
	}
	return h, nil
}

// endpoints returns the first and last complete snapshots in the window
// whose IDs appear in idsQuery (which may take args).
func (s *Store) endpoints(ctx context.Context, since, until time.Time, idsQuery string, args ...any) (*SnapshotInfo, *SnapshotInfo, error) {
	q := `SELECT id, taken_at, command FROM snapshots WHERE complete = 1 AND taken_at BETWEEN ? AND ? AND id IN (` + idsQuery + `) ORDER BY taken_at `
	all := append([]any{since.UnixMilli(), until.UnixMilli()}, args...)
	get := func(order string) (*SnapshotInfo, error) {
		var si SnapshotInfo
		var ts int64
		err := s.db.QueryRowContext(ctx, q+order+` LIMIT 1`, all...).Scan(&si.ID, &ts, &si.Command)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		si.TakenAt = time.UnixMilli(ts)
		return &si, nil
	}
	first, err := get("ASC")
	if err != nil || first == nil {
		return nil, nil, err
	}
	last, err := get("DESC")
	if err != nil || last == nil || last.ID == first.ID {
		return nil, nil, err
	}
	return first, last, nil
}

// compare diffs key->value maps produced by itemsQuery for the window's
// first and last snapshots that have the data.
func (s *Store) compare(ctx context.Context, since, until time.Time, idsQuery, itemsQuery string) (Comparison, error) {
	c := Comparison{Changes: []Change{}}
	first, last, err := s.endpoints(ctx, since, until, idsQuery)
	if err != nil || first == nil {
		return c, err
	}
	c.From, c.To = first, last
	before, err := s.items(ctx, itemsQuery, first.ID)
	if err != nil {
		return c, err
	}
	after, err := s.items(ctx, itemsQuery, last.ID)
	if err != nil {
		return c, err
	}
	for k, a := range after {
		b, ok := before[k]
		switch {
		case !ok:
			c.Changes = append(c.Changes, Change{Kind: "added", Entity: k, After: a})
		case a != b:
			c.Changes = append(c.Changes, Change{Kind: "changed", Entity: k, Before: b, After: a})
		}
	}
	for k, b := range before {
		if _, ok := after[k]; !ok {
			c.Changes = append(c.Changes, Change{Kind: "removed", Entity: k, Before: b})
		}
	}
	sort.Slice(c.Changes, func(i, j int) bool {
		if c.Changes[i].Kind != c.Changes[j].Kind {
			return c.Changes[i].Kind < c.Changes[j].Kind
		}
		return c.Changes[i].Entity < c.Changes[j].Entity
	})
	return c, nil
}

func (s *Store) items(ctx context.Context, q string, id int64) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, q, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	m := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		if old, dup := m[k]; dup && old != v {
			v = old + "; " + v // e.g. two owners of one port
		}
		m[k] = v
	}
	return m, rows.Err()
}

// measureSpec describes a numeric series: ids lists snapshots that have the
// value, value reads it for one snapshot (its last parameter is the ID).
type measureSpec struct {
	name  string
	ids   string
	value string
	args  []any // parameters for both queries, before the snapshot ID
}

func (s *Store) measure(ctx context.Context, since, until time.Time, m measureSpec) (Measure, bool, error) {
	out := Measure{Name: m.name}
	first, last, err := s.endpoints(ctx, since, until, m.ids, m.args...)
	if err != nil || first == nil {
		return out, false, err
	}
	out.From, out.To = first, last
	for _, p := range []struct {
		id  int64
		dst *int64
	}{{first.ID, &out.Before}, {last.ID, &out.After}} {
		if err := s.db.QueryRowContext(ctx, m.value, append(append([]any{}, m.args...), p.id)...).Scan(p.dst); err != nil {
			return out, false, fmt.Errorf("%s: %w", m.name, err)
		}
	}
	return out, true, nil
}

func (s *Store) strings(ctx context.Context, q string, args ...any) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
