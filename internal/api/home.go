package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/mranandkumarsharma/forge/internal/config"
	"github.com/mranandkumarsharma/forge/internal/correlate"
	"github.com/mranandkumarsharma/forge/internal/discover"
	"github.com/mranandkumarsharma/forge/internal/domain"
	"github.com/mranandkumarsharma/forge/internal/gitinfo"
	"github.com/mranandkumarsharma/forge/internal/live"
	"github.com/mranandkumarsharma/forge/internal/report"
	"github.com/mranandkumarsharma/forge/internal/store"
)

// ProjectCard is one project on the home page.
type ProjectCard struct {
	report.ProjectView
	Name         string                `json:"name"`
	Active       bool                  `json:"active"`
	Branch       string                `json:"branch,omitempty"`
	Detached     bool                  `json:"detached,omitempty"`
	Changes      *int                  `json:"changes"` // measured for active projects only
	Watching     []config.Expectation  `json:"watching"`
	Suggestions  []discover.Suggestion `json:"suggestions"` // not yet watched
	Findings     []domain.Finding      `json:"findings"`
	ContainerSet []domain.Container    `json:"container_details"`
	Runnables    []RunnableView        `json:"runnables"`
	// Usage is the combined CPU (% of one core) and memory of the project's
	// processes right now.
	CPUPercent *float64 `json:"cpu_percent"`
	RSSBytes   uint64   `json:"rss_bytes"`
}

// RunnableView is a start command plus whether Forge's last start of it is
// still running.
type RunnableView struct {
	discover.Runnable
	RunningPID int  `json:"running_pid,omitempty"`
	HasLog     bool `json:"has_log"`
}

// Home is the project-first home document.
type Home struct {
	SnapshotID int64                 `json:"snapshot_id"`
	TakenAt    time.Time             `json:"taken_at"`
	Projects   []ProjectCard         `json:"projects"`
	Unassigned []domain.Finding      `json:"other_findings"` // findings not tied to a project
	Collectors []domain.CollectorRun `json:"collectors"`
}

// homeCaches avoids rereading project files and running git every 2 s.
type homeCaches struct {
	git gitinfo.Cache
	mu  sync.Mutex
	sug map[string]sugEntry
	run map[string]runEntry
}

type sugEntry struct {
	at  time.Time
	out []discover.Suggestion
}

func (c *homeCaches) suggestions(root string) []discover.Suggestion {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.sug == nil {
		c.sug = map[string]sugEntry{}
	}
	if e, ok := c.sug[root]; ok && time.Since(e.at) < 30*time.Second {
		return e.out
	}
	out := discover.Suggest(root)
	c.sug[root] = sugEntry{at: time.Now(), out: out}
	return out
}

func (c *homeCaches) runnables(root string) []discover.Runnable {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.run == nil {
		c.run = map[string]runEntry{}
	}
	if e, ok := c.run[root]; ok && time.Since(e.at) < 30*time.Second {
		return e.out
	}
	out := discover.Runnables(root)
	c.run[root] = runEntry{at: time.Now(), out: out}
	return out
}

type runEntry struct {
	at  time.Time
	out []discover.Runnable
}

func (s *Server) home(w http.ResponseWriter, r *http.Request) {
	res, err := s.Live.Current(r.Context())
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "collection failed: "+err.Error())
		return
	}
	writeDoc(w, "home", s.buildHome(r, res))
}

func (s *Server) buildHome(r *http.Request, res live.Result) Home {
	cfg := s.Live.CurrentConfig()
	views := report.BuildProjects(res.Snap, res.Graph, res.SnapshotID, cfg.Projects.Roots, false).Projects

	watchedPorts := map[int]bool{}
	for _, e := range cfg.Expectations {
		watchedPorts[e.Port] = true
	}
	containers := map[string]domain.Container{}
	if res.Snap.Docker != nil {
		for _, c := range res.Snap.Docker.Containers {
			containers[c.ID] = c
		}
	}

	running := map[int]int64{} // PID -> start time: PIDs are reused
	for _, p := range res.Snap.Processes {
		running[p.PID] = p.StartTime.UnixMilli()
	}
	usage := store.UsageByProject(store.Snapshot{Processes: res.Snap.Processes, Relationships: res.Graph.Relationships})
	cards := make([]ProjectCard, 0, len(views))
	portOwner := map[int]int{}         // port -> card index
	containerOwner := map[string]int{} // container ID -> card index
	for _, v := range views {
		card := ProjectCard{ProjectView: v, Name: filepath.Base(v.Root), Active: v.Active(),
			Watching: []config.Expectation{}, Suggestions: []discover.Suggestion{}, Findings: []domain.Finding{}, ContainerSet: []domain.Container{},
			Runnables: []RunnableView{}}
		for _, rn := range s.caches.runnables(v.Root) {
			rv := RunnableView{Runnable: rn}
			if s.Runner != nil {
				if st, ok := s.Runner.ForRunnable(rn.ID); ok {
					rv.HasLog = true
					if start, ok := running[st.PID]; ok && st.StartMS != 0 && start == st.StartMS {
						rv.RunningPID = st.PID
					}
				}
			}
			card.Runnables = append(card.Runnables, rv)
		}
		if u, ok := usage[v.Root]; ok {
			card.CPUPercent, card.RSSBytes = u.CPUPercent, u.RSSBytes
		}
		card.Branch, card.Detached = gitinfo.Branch(v.Root)
		if card.Active && card.Branch != "" {
			card.Changes = s.caches.git.Changes(r.Context(), v.Root)
		}
		for _, e := range cfg.Expectations {
			if e.Project != "" && correlate.Canonical(e.Project) == correlate.Canonical(v.Root) {
				card.Watching = append(card.Watching, e)
			}
		}
		for _, sg := range s.caches.suggestions(v.Root) {
			if !watchedPorts[sg.Port] {
				card.Suggestions = append(card.Suggestions, sg)
			}
		}
		for id, l := range res.Graph.ContainerProject {
			if l.Root == v.Root {
				card.ContainerSet = append(card.ContainerSet, containers[id])
			}
		}
		sort.Slice(card.ContainerSet, func(i, j int) bool { return card.ContainerSet[i].Name < card.ContainerSet[j].Name })
		i := len(cards)
		for _, e := range card.Watching {
			portOwner[e.Port] = i
		}
		for _, sg := range card.Suggestions {
			portOwner[sg.Port] = i
		}
		for _, c := range card.ContainerSet {
			containerOwner[c.ID] = i
		}
		cards = append(cards, card)
	}

	// Attach each finding to the project it concerns.
	var other []domain.Finding
	for _, f := range res.Snap.Findings {
		idx, ok := -1, false
		switch f.Subject.Kind {
		case domain.EntityPort:
			var port int
			fmt.Sscanf(strings.TrimPrefix(f.Subject.Key, "tcp:"), "%d", &port)
			idx, ok = portOwner[port]
		case domain.EntityContainer:
			idx, ok = containerOwner[f.Subject.Key]
		}
		if ok {
			cards[idx].Findings = append(cards[idx].Findings, f)
		} else {
			other = append(other, f)
		}
	}
	if other == nil {
		other = []domain.Finding{}
	}

	sort.SliceStable(cards, func(i, j int) bool {
		a, b := cards[i], cards[j]
		if (len(a.Findings) > 0) != (len(b.Findings) > 0) {
			return len(a.Findings) > 0
		}
		if a.Active != b.Active {
			return a.Active
		}
		return strings.ToLower(a.Name) < strings.ToLower(b.Name)
	})
	return Home{SnapshotID: res.SnapshotID, TakenAt: res.Snap.TakenAt, Projects: cards, Unassigned: other, Collectors: res.Snap.Runs}
}

// WatchRequest adds or removes an expectation.
type WatchRequest struct {
	Name    string `json:"name"`
	Port    int    `json:"port"`
	Owner   string `json:"owner,omitempty"`
	Project string `json:"project,omitempty"`
	URL     string `json:"url,omitempty"`
	Remove  bool   `json:"remove,omitempty"`
	// SetURL updates only the health URL of an existing expectation.
	SetURL bool `json:"set_url,omitempty"`
}

// watch edits the config file's expectations and reloads it. This changes
// only Forge's own configuration.
func (s *Server) watch(w http.ResponseWriter, r *http.Request) {
	if s.ConfigPath == "" {
		writeError(w, http.StatusForbidden, "config editing is disabled")
		return
	}
	var req WatchRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request: "+err.Error())
		return
	}
	var err error
	switch {
	case req.SetURL:
		err = config.SetExpectationURL(s.ConfigPath, req.Name, req.URL)
	case req.Remove:
		err = config.RemoveExpectation(s.ConfigPath, req.Name)
	default:
		if strings.TrimSpace(req.Name) == "" {
			writeError(w, http.StatusBadRequest, "name is required")
			return
		}
		err = config.AddExpectation(s.ConfigPath, config.Expectation{Name: req.Name, Port: req.Port, Owner: req.Owner, Project: req.Project, URL: req.URL})
	}
	if err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	l, err := config.Load(s.ConfigPath)
	if err != nil {
		writeError(w, http.StatusInternalServerError, errors.Join(errors.New("config saved but could not be reloaded"), err).Error())
		return
	}
	s.Live.SetConfig(l.Config)
	writeDoc(w, "watch", map[string]int{"expectations": len(l.Config.Expectations)})
}
