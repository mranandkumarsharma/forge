package store

import (
	"context"
	"fmt"
	"time"
)

// Point is one value at one time.
type Point struct {
	T time.Time `json:"t"`
	V float64   `json:"v"`
}

// Series is a metric over time.
type Series struct {
	Metric string  `json:"metric"`
	Unit   string  `json:"unit"` // percent | bytes | count
	Points []Point `json:"points"`
	// Bucketed is true when points are averages over equal time buckets.
	Bucketed bool `json:"bucketed"`
}

// Commands whose snapshots evaluate rules; findings counts from other
// snapshots would read as a misleading zero.
const ruleCommands = `('health', 'dashboard', 'top', 'agent')`

var metrics = map[string]struct{ unit, query string }{
	"cpu": {"percent", `SELECT s.taken_at, h.cpu_percent FROM host_snapshots h JOIN snapshots s ON s.id = h.snapshot_id
		WHERE h.cpu_percent IS NOT NULL AND s.complete = 1 AND s.taken_at BETWEEN ? AND ? ORDER BY s.taken_at`},
	"memory_available": {"bytes", `SELECT s.taken_at, h.mem_available FROM host_snapshots h JOIN snapshots s ON s.id = h.snapshot_id
		WHERE h.mem_available IS NOT NULL AND s.complete = 1 AND s.taken_at BETWEEN ? AND ? ORDER BY s.taken_at`},
	"disk_free": {"bytes", `SELECT s.taken_at, f.available_bytes FROM filesystem_snapshots f JOIN snapshots s ON s.id = f.snapshot_id
		WHERE f.mount_point = '/System/Volumes/Data' AND s.complete = 1 AND s.taken_at BETWEEN ? AND ? ORDER BY s.taken_at`},
	"processes": {"count", `SELECT s.taken_at, s.process_count FROM snapshots s
		WHERE s.process_count IS NOT NULL AND s.complete = 1 AND s.taken_at BETWEEN ? AND ? ORDER BY s.taken_at`},
	"findings": {"count", `SELECT s.taken_at, (SELECT COUNT(*) FROM findings f WHERE f.snapshot_id = s.id AND f.severity <> 'info')
		FROM snapshots s WHERE s.command IN ` + ruleCommands + ` AND s.complete = 1 AND s.taken_at BETWEEN ? AND ? ORDER BY s.taken_at`},
}

// ProjectSeries returns a project's combined CPU ("cpu") or memory
// ("memory") over time.
func (s *Store) ProjectSeries(ctx context.Context, root, kind string, since, until time.Time, maxPoints int) (Series, error) {
	col, unit := "cpu_percent", "percent"
	switch kind {
	case "cpu":
	case "memory":
		col, unit = "rss_bytes", "bytes"
	default:
		return Series{}, fmt.Errorf("unknown project metric %q (cpu or memory)", kind)
	}
	out := Series{Metric: "project_" + kind, Unit: unit, Points: []Point{}}
	rows, err := s.db.QueryContext(ctx, `SELECT s.taken_at, u.`+col+` FROM project_usage u JOIN snapshots s ON s.id = u.snapshot_id
		WHERE u.root = ? AND u.`+col+` IS NOT NULL AND s.complete = 1 AND s.taken_at BETWEEN ? AND ? ORDER BY s.taken_at`,
		root, since.UnixMilli(), until.UnixMilli())
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var ts int64
		var v float64
		if err := rows.Scan(&ts, &v); err != nil {
			return out, err
		}
		out.Points = append(out.Points, Point{T: time.UnixMilli(ts), V: v})
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	if maxPoints > 0 && len(out.Points) > maxPoints {
		out.Points, out.Bucketed = bucket(out.Points, since, until, maxPoints), true
	}
	return out, nil
}

// Metrics lists the available series names.
func Metrics() []string {
	return []string{"cpu", "memory_available", "disk_free", "processes", "findings"}
}

// Series returns a metric's values in [since, until], averaged into at most
// maxPoints equal time buckets when there are more points than that. Empty
// buckets are omitted, never filled: gaps stay visible.
func (s *Store) Series(ctx context.Context, metric string, since, until time.Time, maxPoints int) (Series, error) {
	m, ok := metrics[metric]
	if !ok {
		return Series{}, fmt.Errorf("unknown metric %q (known: %v)", metric, Metrics())
	}
	out := Series{Metric: metric, Unit: m.unit, Points: []Point{}}
	rows, err := s.db.QueryContext(ctx, m.query, since.UnixMilli(), until.UnixMilli())
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var ts int64
		var v float64
		if err := rows.Scan(&ts, &v); err != nil {
			return out, err
		}
		out.Points = append(out.Points, Point{T: time.UnixMilli(ts), V: v})
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	if maxPoints > 0 && len(out.Points) > maxPoints {
		out.Points, out.Bucketed = bucket(out.Points, since, until, maxPoints), true
	}
	return out, nil
}

func bucket(ps []Point, since, until time.Time, n int) []Point {
	// Points are stored with millisecond precision; compare on the same basis
	// so the first point is not dropped for being a fraction of a ms early.
	since, until = time.UnixMilli(since.UnixMilli()), time.UnixMilli(until.UnixMilli())
	width := until.Sub(since) / time.Duration(n)
	if width <= 0 {
		return ps
	}
	type acc struct {
		sum, tsum float64
		count     int
	}
	buckets := make([]acc, n)
	for _, p := range ps {
		i := min(max(int(p.T.Sub(since)/width), 0), n-1)
		buckets[i].sum += p.V
		buckets[i].tsum += float64(p.T.UnixMilli())
		buckets[i].count++
	}
	out := make([]Point, 0, n)
	for _, b := range buckets {
		if b.count > 0 {
			c := float64(b.count)
			out = append(out, Point{T: time.UnixMilli(int64(b.tsum / c)), V: b.sum / c})
		}
	}
	return out
}
