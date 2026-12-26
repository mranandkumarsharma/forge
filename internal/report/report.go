// Package report builds the JSON documents Forge prints with --json and
// serves from its local API. Both use these builders, so the CLI and the
// dashboards always show the same data. Builders are pure: they never collect.
package report

import (
	"os/user"
	"sort"
	"strconv"
	"time"

	"github.com/mranandkumarsharma/forge/internal/config"
	"github.com/mranandkumarsharma/forge/internal/correlate"
	"github.com/mranandkumarsharma/forge/internal/domain"
	"github.com/mranandkumarsharma/forge/internal/store"
)

// ProcessView is a process plus its owner's display name.
type ProcessView struct {
	domain.Process
	User string `json:"user"`
	// StartMS identifies the process for actions (PID + start time).
	StartMS int64 `json:"start_time_ms"`
}

// ListenerView is a listener joined to its owning process.
type ListenerView struct {
	domain.Listener
	ProcessName *string    `json:"process_name"`
	User        *string    `json:"user"`
	StartTime   *time.Time `json:"process_start_time"`
	// Container is set when the listener is the engine's forwarder for a
	// container's published port.
	Container *string `json:"container,omitempty"`
}

// UserNames caches UID lookups. Without cgo, os/user reads /etc/passwd,
// which on macOS lists system accounts but not regular users; those fall
// back to the numeric UID.
type UserNames map[int]string

// Name returns "you" for the current user, else a username or UID.
func (u UserNames) Name(uid int, own bool) string {
	if own {
		return "you"
	}
	if n, ok := u[uid]; ok {
		return n
	}
	n := strconv.Itoa(uid)
	if usr, err := user.LookupId(n); err == nil && usr.Username != "" {
		n = usr.Username
	}
	u[uid] = n
	return n
}

// ProcessIndex maps PID to process.
func ProcessIndex(ps []domain.Process) map[int]domain.Process {
	m := make(map[int]domain.Process, len(ps))
	for _, p := range ps {
		m[p.PID] = p
	}
	return m
}

func processViews(ps []domain.Process, names UserNames) []ProcessView {
	out := make([]ProcessView, len(ps))
	for i, p := range ps {
		out[i] = ProcessView{Process: p, User: names.Name(p.UID, p.Own), StartMS: p.StartTime.UnixMilli()}
	}
	return out
}

// Listeners joins listeners to owning processes and forwarded containers.
func Listeners(ls []domain.Listener, procs map[int]domain.Process, g *correlate.Graph, names UserNames) []ListenerView {
	out := make([]ListenerView, 0, len(ls))
	for _, l := range ls {
		v := ListenerView{Listener: l}
		if l.PID != nil {
			if p, ok := procs[*l.PID]; ok {
				name, u, start := p.Name, names.Name(p.UID, p.Own), p.StartTime
				v.ProcessName, v.User, v.StartTime = &name, &u, &start
			}
		}
		if g != nil {
			if c, ok := g.ListenerContainer[correlate.ListenerKey(l)]; ok {
				name := c.Name
				v.Container = &name
			}
		}
		out = append(out, v)
	}
	return out
}

// TopBy returns up to n processes with a known value, highest first.
func TopBy(ps []ProcessView, n int, val func(ProcessView) (float64, bool)) []ProcessView {
	var known []ProcessView
	for _, p := range ps {
		if _, ok := val(p); ok {
			known = append(known, p)
		}
	}
	sort.SliceStable(known, func(i, j int) bool {
		a, _ := val(known[i])
		b, _ := val(known[j])
		return a > b
	})
	if len(known) > n {
		known = known[:n]
	}
	return known
}

// ByCPU and ByRSS are TopBy keys.
func ByCPU(p ProcessView) (float64, bool) {
	if p.CPUPercent == nil {
		return 0, false
	}
	return *p.CPUPercent, true
}

func ByRSS(p ProcessView) (float64, bool) {
	if p.RSSBytes == nil {
		return 0, false
	}
	return float64(*p.RSSBytes), true
}

// RunningOnly filters running containers.
func RunningOnly(cs []domain.Container) []domain.Container {
	out := []domain.Container{}
	for _, c := range cs {
		if c.State == "running" {
			out = append(out, c)
		}
	}
	return out
}

// ---- inspect ----

// Inspect is the JSON shape of `forge inspect --json`.
type Inspect struct {
	SnapshotID   int64               `json:"snapshot_id"`
	TakenAt      time.Time           `json:"taken_at"`
	Host         *domain.Host        `json:"host"`
	ProcessCount int                 `json:"process_count"`
	TopCPU       []ProcessView       `json:"top_cpu"`
	TopMemory    []ProcessView       `json:"top_memory"`
	Listeners    []ListenerView      `json:"tcp_listeners"`
	Filesystems  []domain.Filesystem `json:"filesystems"`
	// Containers are the running containers; nil if Docker is unavailable.
	Containers []domain.Container    `json:"running_containers"`
	Collectors []domain.CollectorRun `json:"collectors"`
}

// BuildInspect builds the inspect report. g may be nil.
func BuildInspect(snap store.Snapshot, g *correlate.Graph, id int64, top int) Inspect {
	names := UserNames{}
	views := processViews(snap.Processes, names)
	var tcp []domain.Listener
	for _, l := range snap.Listeners {
		if l.Protocol == domain.TCP {
			tcp = append(tcp, l)
		}
	}
	rep := Inspect{
		SnapshotID: id, TakenAt: snap.TakenAt, Host: snap.Host, ProcessCount: len(snap.Processes),
		TopCPU:      TopBy(views, top, ByCPU),
		TopMemory:   TopBy(views, top, ByRSS),
		Listeners:   Listeners(tcp, ProcessIndex(snap.Processes), g, names),
		Filesystems: snap.Filesystems,
		Collectors:  snap.Runs,
	}
	if snap.Docker != nil {
		rep.Containers = RunningOnly(snap.Docker.Containers)
	}
	return rep
}

// ---- processes ----

// ProcessRow is a process with its project link, if any.
type ProcessRow struct {
	ProcessView
	Project           *string            `json:"project"`
	ProjectConfidence *domain.Confidence `json:"project_confidence"`
}

// Processes is the full process list, used by the dashboards.
type Processes struct {
	SnapshotID int64                 `json:"snapshot_id"`
	TakenAt    time.Time             `json:"taken_at"`
	Processes  []ProcessRow          `json:"processes"`
	Collectors []domain.CollectorRun `json:"collectors"`
}

// BuildProcesses lists every process with its project link, if any.
func BuildProcesses(snap store.Snapshot, g correlate.Graph, id int64) Processes {
	views := processViews(snap.Processes, UserNames{})
	rows := make([]ProcessRow, len(views))
	for i, v := range views {
		rows[i] = ProcessRow{ProcessView: v}
		if l, ok := g.ProcessProject[v.ProcessKey]; ok {
			root, conf := l.Root, l.Confidence
			rows[i].Project, rows[i].ProjectConfidence = &root, &conf
		}
	}
	return Processes{SnapshotID: id, TakenAt: snap.TakenAt, Processes: rows, Collectors: snap.Runs}
}

// ---- ports ----

// Ports is the JSON shape of `forge ports --json`.
type Ports struct {
	SnapshotID int64                 `json:"snapshot_id"`
	TakenAt    time.Time             `json:"taken_at"`
	Listeners  []ListenerView        `json:"listeners"`
	Collectors []domain.CollectorRun `json:"collectors"`
}

// BuildPorts filters listeners: TCP unless udp, and only port if non-zero.
func BuildPorts(snap store.Snapshot, g *correlate.Graph, id int64, udp bool, port int) Ports {
	var shown []domain.Listener
	for _, l := range snap.Listeners {
		if (l.Protocol == domain.TCP || udp) && (port == 0 || l.Port == port) {
			shown = append(shown, l)
		}
	}
	return Ports{SnapshotID: id, TakenAt: snap.TakenAt, Collectors: snap.Runs,
		Listeners: Listeners(shown, ProcessIndex(snap.Processes), g, UserNames{})}
}

// ---- docker ----

// Docker is the JSON shape of `forge docker --json`. Docker is nil when the
// engine could not be reached; Collectors says why.
type Docker struct {
	SnapshotID int64                 `json:"snapshot_id"`
	TakenAt    time.Time             `json:"taken_at"`
	Docker     *domain.Docker        `json:"docker"`
	Collectors []domain.CollectorRun `json:"collectors"`
}

func BuildDocker(snap store.Snapshot, id int64) Docker {
	return Docker{SnapshotID: id, TakenAt: snap.TakenAt, Docker: snap.Docker, Collectors: snap.Runs}
}

// ---- disk ----

// Disk is the JSON shape of `forge disk --json`.
type Disk struct {
	SnapshotID  int64                 `json:"snapshot_id"`
	TakenAt     time.Time             `json:"taken_at"`
	Filesystems []domain.Filesystem   `json:"filesystems"`
	Directories []domain.DirUsage     `json:"directories"`
	Collectors  []domain.CollectorRun `json:"collectors"`
}

func BuildDisk(snap store.Snapshot, id int64) Disk {
	return Disk{SnapshotID: id, TakenAt: snap.TakenAt, Filesystems: snap.Filesystems, Directories: snap.Dirs, Collectors: snap.Runs}
}

// ---- projects ----

// LinkedProcess is a process linked to a project, with link confidence.
type LinkedProcess struct {
	PID        int               `json:"pid"`
	StartTime  int64             `json:"start_time_ms"` // identifies the process for actions
	Own        bool              `json:"own"`
	Name       string            `json:"name"`
	Confidence domain.Confidence `json:"confidence"`
	Evidence   string            `json:"evidence"`
	// Ports are the TCP ports this process listens on: a server.
	Ports []int `json:"ports"`
}

// ProjectView is a project with what is running for it.
type ProjectView struct {
	domain.Project
	Processes  []LinkedProcess `json:"processes"`
	Ports      []int           `json:"ports"`
	Containers []string        `json:"containers"`
}

// Active reports whether anything is running for the project.
func (v ProjectView) Active() bool { return len(v.Processes)+len(v.Ports)+len(v.Containers) > 0 }

// Projects is the JSON shape of `forge projects --json`.
type Projects struct {
	SnapshotID int64                 `json:"snapshot_id"`
	TakenAt    time.Time             `json:"taken_at"`
	Roots      []string              `json:"roots"`
	Projects   []ProjectView         `json:"projects"`
	Collectors []domain.CollectorRun `json:"collectors"`
}

// BuildProjects lists projects with linked processes, ports, and containers.
func BuildProjects(snap store.Snapshot, g correlate.Graph, id int64, roots []string, activeOnly bool) Projects {
	byRoot := map[string]*ProjectView{}
	var order []*ProjectView
	for _, p := range snap.Projects {
		v := &ProjectView{Project: p, Processes: []LinkedProcess{}, Ports: []int{}, Containers: []string{}}
		byRoot[p.Root] = v
		order = append(order, v)
	}
	pidPorts := map[int][]int{}
	for _, l := range snap.Listeners {
		if l.Protocol == domain.TCP && l.PID != nil && !containsInt(pidPorts[*l.PID], l.Port) {
			pidPorts[*l.PID] = append(pidPorts[*l.PID], l.Port)
		}
	}
	pidRoot := map[int]string{}
	for _, p := range snap.Processes {
		if l, ok := g.ProcessProject[p.ProcessKey]; ok {
			if v := byRoot[l.Root]; v != nil {
				ports := pidPorts[p.PID]
				if ports == nil {
					ports = []int{}
				}
				sort.Ints(ports)
				v.Processes = append(v.Processes, LinkedProcess{PID: p.PID, StartTime: p.StartTime.UnixMilli(), Own: p.Own, Name: p.Name, Confidence: l.Confidence, Evidence: l.Evidence, Ports: ports})
				pidRoot[p.PID] = l.Root
			}
		}
	}
	type rootPort struct {
		root string
		port int
	}
	seenPort := map[rootPort]bool{}
	addPort := func(root string, port int) {
		k := rootPort{root, port}
		if v := byRoot[root]; v != nil && !seenPort[k] {
			seenPort[k] = true
			v.Ports = append(v.Ports, port)
		}
	}
	for _, l := range snap.Listeners {
		if l.Protocol != domain.TCP {
			continue
		}
		if l.PID != nil {
			if root, ok := pidRoot[*l.PID]; ok {
				addPort(root, l.Port)
			}
		}
		if c, ok := g.ListenerContainer[correlate.ListenerKey(l)]; ok {
			if cl, ok := g.ContainerProject[c.ID]; ok {
				addPort(cl.Root, l.Port)
			}
		}
	}
	if snap.Docker != nil {
		for _, c := range snap.Docker.Containers {
			if l, ok := g.ContainerProject[c.ID]; ok && byRoot[l.Root] != nil {
				byRoot[l.Root].Containers = append(byRoot[l.Root].Containers, c.Name+" ("+c.State+")")
			}
		}
	}
	views := []ProjectView{}
	for _, v := range order {
		sort.Ints(v.Ports)
		if !activeOnly || v.Active() {
			views = append(views, *v)
		}
	}
	if roots == nil {
		roots = []string{}
	}
	return Projects{SnapshotID: id, TakenAt: snap.TakenAt, Roots: roots, Projects: views, Collectors: snap.Runs}
}

func containsInt(xs []int, x int) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

// ---- health ----

// Health is the JSON shape of `forge health --json`.
type Health struct {
	SnapshotID   int64                 `json:"snapshot_id"`
	TakenAt      time.Time             `json:"taken_at"`
	Findings     []domain.Finding      `json:"findings"`
	Expectations int                   `json:"expectations_configured"`
	Collectors   []domain.CollectorRun `json:"collectors"`
}

func BuildHealth(snap store.Snapshot, id int64, cfg config.Config) Health {
	fs := snap.Findings
	if fs == nil {
		fs = []domain.Finding{}
	}
	return Health{SnapshotID: id, TakenAt: snap.TakenAt, Findings: fs, Expectations: len(cfg.Expectations), Collectors: snap.Runs}
}

// HasProblems reports whether any finding is a warning or error.
func (h Health) HasProblems() bool {
	for _, f := range h.Findings {
		if f.Severity.Rank() >= domain.SeverityWarning.Rank() {
			return true
		}
	}
	return false
}
