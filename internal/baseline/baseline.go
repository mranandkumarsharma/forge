// Package baseline captures what a project's environment looks like and
// compares two captures, to answer "what changed since it last worked?".
// It keeps versions, file hashes, and variable names. It never keeps
// variable values or file contents.
package baseline

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"time"

	"github.com/mranandkumarsharma/forge/internal/collectors/docker"
	"github.com/mranandkumarsharma/forge/internal/correlate"
	"github.com/mranandkumarsharma/forge/internal/devenv"
	"github.com/mranandkumarsharma/forge/internal/discover"
	"github.com/mranandkumarsharma/forge/internal/domain"
	"github.com/mranandkumarsharma/forge/internal/gitinfo"
	"github.com/mranandkumarsharma/forge/internal/projcheck"
	"github.com/mranandkumarsharma/forge/internal/store"
	"github.com/mranandkumarsharma/forge/internal/toolchain"
)

// State is one capture. Nil maps mean "not observed" and are not compared.
type State struct {
	Git        *Git                 `json:"git,omitempty"`
	Tools      map[string]string    `json:"tools"`      // runtime -> version
	Containers map[string]Container `json:"containers"` // Compose service or container name
	Ports      map[string]string    `json:"ports"`      // port -> owner, "" if free
	Services   map[string]string    `json:"services"`   // forge.yaml service -> state
	Files      map[string]string    `json:"files"`      // relative path -> SHA-256 prefix
	Env        map[string]EnvFile   `json:"env"`        // relative path -> names
	System     map[string]string    `json:"system"`
}

// Git is the checked-out revision.
type Git struct {
	Branch  string `json:"branch"`
	Commit  string `json:"commit"`
	Changes *int   `json:"changes"` // uncommitted files
}

// Container is what ran for a service. ImageID tells two builds of the
// same tag apart.
type Container struct {
	Image   string `json:"image"`
	ImageID string `json:"image_id"`
}

// EnvFile records an env file's variable names.
type EnvFile struct {
	Names    []string  `json:"names"`
	Modified time.Time `json:"modified"`
}

// watched are the files whose content decides what gets installed or run.
var watched = []string{
	devenv.FileName, "package.json", "package-lock.json", "pnpm-lock.yaml", "yarn.lock", "bun.lock", "bun.lockb",
	"go.mod", "go.sum", "requirements.txt", "pyproject.toml", "poetry.lock", "uv.lock", "Pipfile.lock", "Gemfile.lock", "Cargo.lock",
	"compose.yaml", "compose.yml", "docker-compose.yaml", "docker-compose.yml", "Dockerfile", "Procfile", "Makefile",
	".nvmrc", ".node-version", ".python-version", ".ruby-version", ".java-version", ".tool-versions",
}

// ephemeralPort is where macOS starts handing out temporary ports.
const ephemeralPort = 49152

// Capture records the project's current state. also lists ports to record
// even if nothing suggests them now, so they can be compared.
func Capture(ctx context.Context, root string, snap store.Snapshot, obs devenv.Observer, also []string) State {
	root = correlate.Canonical(root) // as devenv.Load does
	s := State{Tools: map[string]string{}, Files: map[string]string{}, Env: map[string]EnvFile{}, System: map[string]string{}}
	dirs := []string{root}
	ports := map[int]bool{}
	for _, p := range also {
		var n int
		if _, err := fmt.Sscan(p, &n); err == nil {
			ports[n] = true
		}
	}
	spec, err := devenv.Load(root)
	if err == nil {
		dirs = spec.Dirs()
		s.Services = map[string]string{}
		for _, st := range obs.Evaluate(ctx, spec, snap) {
			if st.State != devenv.Task && st.State != devenv.Unknown {
				s.Services[st.Name] = string(st.State)
			}
			if st.Port > 0 {
				ports[st.Port] = true
			}
		}
	} else {
		for _, sg := range discover.Suggest(root) {
			ports[sg.Port] = true
		}
	}

	for _, dir := range dirs {
		rel, _ := filepath.Rel(root, dir)
		for _, tool := range toolchain.Uses(dir) {
			key := tool
			if rel != "." {
				key += " in " + rel
			}
			if v, err := toolchain.Find(ctx, tool, dir); err == nil {
				s.Tools[key] = v.Version
			} else {
				s.Tools[key] = "not available"
			}
		}
		for _, f := range watched {
			if h := hash(filepath.Join(dir, f)); h != "" {
				s.Files[filepath.Join(rel, f)] = h
			}
		}
		for _, f := range projcheck.EnvFiles {
			p := filepath.Join(dir, f)
			names, err := projcheck.EnvNames(p)
			info, serr := os.Stat(p)
			if err != nil || serr != nil {
				continue
			}
			e := EnvFile{Names: []string{}, Modified: info.ModTime().UTC().Truncate(time.Second)}
			for n := range names {
				e.Names = append(e.Names, n)
			}
			sort.Strings(e.Names)
			s.Env[filepath.Join(rel, f)] = e
		}
	}
	s.Git = captureGit(ctx, root)
	if snap.Host != nil {
		s.System["macOS"] = snap.Host.OSVersion
	}

	g := correlate.Build(correlate.Input{Processes: snap.Processes, Listeners: snap.Listeners, Docker: snap.Docker,
		Projects: []domain.Project{{Root: root}}, Forwarders: docker.Forwarders})
	if snap.Docker != nil {
		s.System["Docker engine"] = strings.TrimSpace(snap.Docker.Engine.Kind + " " + snap.Docker.Engine.Version)
		s.Containers = containers(snap.Docker, g)
	}
	if observed(snap, "ports") && observed(snap, "processes") {
		s.Ports = portOwners(snap, g, ports)
	}
	return s
}

func observed(snap store.Snapshot, collector string) bool {
	for _, r := range snap.Runs {
		if r.Collector == collector {
			return r.Status != domain.RunFailed
		}
	}
	return false
}

func containers(d *domain.Docker, g correlate.Graph) map[string]Container {
	images := map[string]string{}
	for _, img := range d.Images {
		for _, t := range img.Tags {
			images[t] = img.ID
		}
	}
	out := map[string]Container{}
	for _, c := range d.Containers {
		if _, ours := g.ContainerProject[c.ID]; !ours || c.State != "running" {
			continue
		}
		name := c.ComposeService
		if name == "" {
			name = c.Name
		}
		id := images[c.Image]
		if id == "" {
			id = images[c.Image+":latest"]
		}
		out[name] = Container{Image: c.Image, ImageID: short(strings.TrimPrefix(id, "sha256:"))}
	}
	return out
}

func portOwners(snap store.Snapshot, g correlate.Graph, want map[int]bool) map[string]string {
	procs := map[int]domain.Process{}
	for _, p := range snap.Processes {
		procs[p.PID] = p
	}
	owners := map[int]map[string]bool{}
	for p := range want {
		owners[p] = map[string]bool{}
	}
	for _, l := range snap.Listeners {
		if l.Protocol != domain.TCP {
			continue
		}
		name, ours := "another user's process", false
		if c, ok := g.ListenerContainer[correlate.ListenerKey(l)]; ok {
			name = "container " + c.Name
			_, ours = g.ContainerProject[c.ID]
		} else if l.PID != nil {
			if p, ok := procs[*l.PID]; ok {
				name = p.Name
				link, ok := g.ProcessProject[p.ProcessKey]
				ours = ok && link.Confidence != domain.ConfidenceLow
				if !ours {
					name += " (outside the project)"
				}
			}
		}
		if !want[l.Port] && (!ours || l.Port >= ephemeralPort) {
			continue
		}
		if owners[l.Port] == nil {
			owners[l.Port] = map[string]bool{}
		}
		owners[l.Port][name] = true
	}
	out := map[string]string{}
	for p, names := range owners {
		var ns []string
		for n := range names {
			ns = append(ns, n)
		}
		sort.Strings(ns)
		out[fmt.Sprint(p)] = strings.Join(ns, ", ")
	}
	return out
}

func captureGit(ctx context.Context, root string) *Git {
	branch, _ := gitinfo.Branch(root)
	if branch == "" {
		return nil
	}
	g := &Git{Branch: branch, Changes: (&gitinfo.Cache{}).Changes(ctx, root)}
	g.Commit = git(ctx, root, "rev-parse", "HEAD")
	return g
}

func git(ctx context.Context, root string, args ...string) string {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "git", append([]string{"--no-optional-locks", "-C", root}, args...)...).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// CommitsBetween describes how two commits relate, or "" if git cannot say.
func CommitsBetween(ctx context.Context, root, from, to string) string {
	if from == "" || to == "" || from == to {
		return ""
	}
	out := strings.Fields(git(ctx, root, "rev-list", "--left-right", "--count", from+"..."+to))
	if len(out) != 2 {
		return ""
	}
	switch {
	case out[0] == "0":
		return out[1] + " new commit(s)"
	case out[1] == "0":
		return out[0] + " commit(s) back"
	}
	return fmt.Sprintf("%s new commit(s), %s no longer included", out[1], out[0])
}

func hash(path string) string {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 64<<20 {
		return ""
	}
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil)[:8])
}

func short(s string) string {
	if len(s) > 12 {
		return s[:12]
	}
	return s
}

// Equal reports whether two states are the same for comparison purposes.
func Equal(a, b State) bool {
	cs, _ := Diff(a, b)
	return len(cs) == 0 && reflect.DeepEqual(a.Git, b.Git)
}
