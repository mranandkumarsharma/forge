package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/mranandkumarsharma/forge/internal/domain"
)

// Snapshot is everything one command observed. Nil or empty parts were not
// collected by that command.
type Snapshot struct {
	Command       string
	TakenAt       time.Time
	Host          *domain.Host
	Processes     []domain.Process
	Listeners     []domain.Listener
	Filesystems   []domain.Filesystem
	Dirs          []domain.DirUsage
	Docker        *domain.Docker
	Projects      []domain.Project
	HTTPChecks    []domain.HTTPCheck // not persisted; findings carry the evidence
	Findings      []domain.Finding
	Relationships []domain.Relationship
	Runs          []domain.CollectorRun
}

// SaveSnapshot writes s in a single transaction and returns its ID. An
// interruption leaves no partial snapshot behind.
func (s *Store) SaveSnapshot(ctx context.Context, snap Snapshot) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit

	var count any // NULL when the command did not list processes
	if snap.Processes != nil {
		count = len(snap.Processes)
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO snapshots(taken_at, command, process_count) VALUES (?, ?, ?)`, snap.TakenAt.UnixMilli(), snap.Command, count)
	if err != nil {
		return 0, fmt.Errorf("inserting snapshot: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}

	steps := []func(context.Context, *sql.Tx, int64, Snapshot) error{
		saveRuns, saveHost, saveProcesses, saveListeners, saveFilesystems, saveDirs, saveDocker, saveProjects,
		saveFindings, saveRelationships, saveProjectUsage,
	}
	for _, step := range steps {
		if err := step(ctx, tx, id, snap); err != nil {
			return 0, err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE snapshots SET complete = 1 WHERE id = ?`, id); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("committing snapshot: %w", err)
	}
	return id, nil
}

// insertMany prepares q once and executes it for each row.
func insertMany(ctx context.Context, tx *sql.Tx, table, q string, n int, args func(i int) []any) error {
	if n == 0 {
		return nil
	}
	stmt, err := tx.PrepareContext(ctx, q)
	if err != nil {
		return fmt.Errorf("preparing %s insert: %w", table, err)
	}
	defer stmt.Close()
	for i := 0; i < n; i++ {
		if _, err := stmt.ExecContext(ctx, args(i)...); err != nil {
			return fmt.Errorf("inserting into %s: %w", table, err)
		}
	}
	return nil
}

func saveRuns(ctx context.Context, tx *sql.Tx, id int64, s Snapshot) error {
	return insertMany(ctx, tx, "collector_runs",
		`INSERT INTO collector_runs(snapshot_id, collector, status, fail_kind, error, started_at, duration_ms, records, warnings)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, len(s.Runs), func(i int) []any {
			r := s.Runs[i]
			w, _ := json.Marshal(r.Warnings)
			if r.Warnings == nil {
				w = []byte("[]")
			}
			return []any{id, r.Collector, string(r.Status), nullStr(string(r.FailKind)), nullStr(r.Error),
				r.StartedAt.UnixMilli(), r.Duration.Milliseconds(), r.Records, string(w)}
		})
}

func saveHost(ctx context.Context, tx *sql.Tx, id int64, s Snapshot) error {
	h := s.Host
	if h == nil {
		return nil
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO host_snapshots(snapshot_id, os_version, arch, cpu_count, cpu_percent, mem_total, mem_available, mem_pressure)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		id, h.OSVersion, h.Arch, h.CPUCount, h.CPUPercent, int64(h.MemTotal), nullU64(h.MemAvailable), h.MemPressure)
	if err != nil {
		return fmt.Errorf("inserting host: %w", err)
	}
	return nil
}

// TopProcesses is how many of the heaviest CPU and memory users each
// snapshot keeps besides port owners and project members.
const TopProcesses = 25

// historyProcesses selects the processes worth keeping in history: owners of
// listening sockets (port history shows their names), processes linked to a
// project, and the top CPU and memory users. On a typical Mac this is a few
// dozen of ~1,000 processes, which keeps a snapshot small.
func historyProcesses(s Snapshot) []domain.Process {
	keep := map[int]bool{}
	for _, l := range s.Listeners {
		if l.PID != nil {
			keep[*l.PID] = true
		}
	}
	for _, r := range s.Relationships {
		if r.From.Kind == domain.EntityProcess {
			if pid, _, ok := strings.Cut(r.From.Key, "@"); ok {
				if n, err := strconv.Atoi(pid); err == nil {
					keep[n] = true
				}
			}
		}
	}
	top := func(val func(domain.Process) float64) {
		ps := append([]domain.Process(nil), s.Processes...)
		sort.Slice(ps, func(i, j int) bool { return val(ps[i]) > val(ps[j]) })
		for i := 0; i < len(ps) && i < TopProcesses; i++ {
			keep[ps[i].PID] = true
		}
	}
	top(func(p domain.Process) float64 {
		if p.CPUPercent == nil {
			return -1
		}
		return *p.CPUPercent
	})
	top(func(p domain.Process) float64 {
		if p.RSSBytes == nil {
			return -1
		}
		return float64(*p.RSSBytes)
	})
	out := make([]domain.Process, 0, len(keep))
	for _, p := range s.Processes {
		if keep[p.PID] {
			out = append(out, p)
		}
	}
	return out
}

func saveProcesses(ctx context.Context, tx *sql.Tx, id int64, s Snapshot) error {
	kept := historyProcesses(s)
	return insertMany(ctx, tx, "process_snapshots",
		`INSERT OR IGNORE INTO process_snapshots(snapshot_id, pid, start_time, ppid, uid, name, exe_path, cwd, cpu_percent, rss_bytes)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, len(kept), func(i int) []any {
			p := kept[i]
			return []any{id, p.PID, p.StartTime.UnixMilli(), p.PPID, p.UID, p.Name, p.ExePath, p.Cwd, p.CPUPercent, nullU64(p.RSSBytes)}
		})
}

func saveListeners(ctx context.Context, tx *sql.Tx, id int64, s Snapshot) error {
	starts := map[int]int64{}
	for _, p := range s.Processes {
		starts[p.PID] = p.StartTime.UnixMilli()
	}
	return insertMany(ctx, tx, "listening_ports",
		`INSERT INTO listening_ports(snapshot_id, protocol, family, address, port, pid, process_start, source)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, len(s.Listeners), func(i int) []any {
			l := s.Listeners[i]
			var start any
			if l.PID != nil {
				if st, ok := starts[*l.PID]; ok {
					start = st
				}
			}
			return []any{id, string(l.Protocol), l.Family, l.Address, l.Port, l.PID, start, l.Source}
		})
}

func saveFilesystems(ctx context.Context, tx *sql.Tx, id int64, s Snapshot) error {
	return insertMany(ctx, tx, "filesystem_snapshots",
		`INSERT OR IGNORE INTO filesystem_snapshots(snapshot_id, mount_point, device, fs_type, read_only, total_bytes, used_bytes, available_bytes)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, len(s.Filesystems), func(i int) []any {
			f := s.Filesystems[i]
			return []any{id, f.MountPoint, f.Device, f.Type, f.ReadOnly, int64(f.TotalBytes), int64(f.UsedBytes), int64(f.AvailableBytes)}
		})
}

func saveDirs(ctx context.Context, tx *sql.Tx, id int64, s Snapshot) error {
	return insertMany(ctx, tx, "dir_usage",
		`INSERT OR IGNORE INTO dir_usage(snapshot_id, path, allocated_bytes, files, complete, unreadable, stop_reason)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`, len(s.Dirs), func(i int) []any {
			d := s.Dirs[i]
			return []any{id, d.Path, int64(d.AllocatedBytes), d.Files, d.Complete, d.Unreadable, nullStr(d.StopReason)}
		})
}

func saveDocker(ctx context.Context, tx *sql.Tx, id int64, s Snapshot) error {
	d := s.Docker
	if d == nil {
		return nil
	}
	var imgBytes uint64
	for _, im := range d.Images {
		imgBytes += im.SizeBytes
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO docker_engine_snapshots(snapshot_id, context, endpoint, kind, version, images, image_bytes, volumes)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, id, d.Engine.Context, d.Engine.Endpoint, d.Engine.Kind, d.Engine.Version,
		len(d.Images), int64(imgBytes), len(d.Volumes)); err != nil {
		return fmt.Errorf("inserting docker engine: %w", err)
	}
	return insertMany(ctx, tx, "container_snapshots",
		`INSERT OR IGNORE INTO container_snapshots(snapshot_id, docker_context, container_id, name, image, state, health, ports,
		   status, mounts, compose_project, compose_service, compose_working_dir)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, len(d.Containers), func(i int) []any {
			c := d.Containers[i]
			ports, _ := json.Marshal(c.Ports)
			mounts, _ := json.Marshal(c.Mounts)
			return []any{id, d.Engine.Context, c.ID, c.Name, c.Image, c.State, c.Health, string(ports),
				c.Status, string(mounts), nullStr(c.ComposeProject), nullStr(c.ComposeService), nullStr(c.ComposeWorkingDir)}
		})
}

// saveProjects upserts discovered projects. Projects are not per-snapshot:
// first_seen and last_seen track when each root was discovered.
func saveProjects(ctx context.Context, tx *sql.Tx, _ int64, s Snapshot) error {
	ts := s.TakenAt.UnixMilli()
	return insertMany(ctx, tx, "projects",
		`INSERT INTO projects(root, markers, first_seen, last_seen) VALUES (?, ?, ?, ?)
		 ON CONFLICT(root) DO UPDATE SET markers = excluded.markers, last_seen = excluded.last_seen`,
		len(s.Projects), func(i int) []any {
			p := s.Projects[i]
			m, _ := json.Marshal(p.Markers)
			return []any{p.Root, string(m), ts, ts}
		})
}

func saveFindings(ctx context.Context, tx *sql.Tx, id int64, s Snapshot) error {
	return insertMany(ctx, tx, "findings",
		`INSERT INTO findings(finding_id, snapshot_id, rule_id, severity, title, explanation, evidence, confidence, next_step, subject)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, len(s.Findings), func(i int) []any {
			f := s.Findings[i]
			evidence, _ := json.Marshal(f.Evidence)
			subject, _ := json.Marshal(f.Subject)
			return []any{f.ID, id, f.RuleID, string(f.Severity), f.Title, f.Explanation, string(evidence), string(f.Confidence), f.NextStep, string(subject)}
		})
}

func saveRelationships(ctx context.Context, tx *sql.Tx, id int64, s Snapshot) error {
	return insertMany(ctx, tx, "relationships",
		`INSERT INTO relationships(snapshot_id, from_kind, from_key, to_kind, to_key, relation, evidence, confidence)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, len(s.Relationships), func(i int) []any {
			r := s.Relationships[i]
			evidence, _ := json.Marshal(r.Evidence)
			return []any{id, string(r.From.Kind), r.From.Key, string(r.To.Kind), r.To.Key, r.Relation, string(evidence), string(r.Confidence)}
		})
}

// ProjectUsage is the combined usage of one project's processes.
type ProjectUsage struct {
	CPUPercent *float64
	RSSBytes   uint64
	Processes  int
}

// UsageByProject sums CPU and memory of processes linked to each project
// (from the snapshot's in_project relationships).
func UsageByProject(s Snapshot) map[string]ProjectUsage {
	procs := make(map[string]domain.Process, len(s.Processes))
	for _, p := range s.Processes {
		procs[p.ProcessKey.String()] = p
	}
	out := map[string]ProjectUsage{}
	for _, r := range s.Relationships {
		if r.Relation != "in_project" || r.From.Kind != domain.EntityProcess {
			continue
		}
		p, ok := procs[r.From.Key]
		if !ok {
			continue
		}
		u := out[r.To.Key]
		u.Processes++
		if p.RSSBytes != nil {
			u.RSSBytes += *p.RSSBytes
		}
		if p.CPUPercent != nil {
			v := *p.CPUPercent
			if u.CPUPercent != nil {
				v += *u.CPUPercent
			}
			u.CPUPercent = &v
		}
		out[r.To.Key] = u
	}
	return out
}

func saveProjectUsage(ctx context.Context, tx *sql.Tx, id int64, s Snapshot) error {
	usage := UsageByProject(s)
	roots := make([]string, 0, len(usage))
	for r := range usage {
		roots = append(roots, r)
	}
	sort.Strings(roots)
	return insertMany(ctx, tx, "project_usage",
		`INSERT OR IGNORE INTO project_usage(snapshot_id, root, cpu_percent, rss_bytes, processes) VALUES (?, ?, ?, ?, ?)`,
		len(roots), func(i int) []any {
			u := usage[roots[i]]
			return []any{id, roots[i], u.CPUPercent, int64(u.RSSBytes), u.Processes}
		})
}

func nullStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func nullU64(p *uint64) any {
	if p == nil {
		return nil
	}
	return int64(*p)
}
