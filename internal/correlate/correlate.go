// Package correlate links processes, listeners, containers, and projects.
//
// Every relationship carries evidence and a confidence. Names are never used
// as evidence on their own (Agent.md section 10).
package correlate

import (
	"fmt"
	"path/filepath"
	"sort"

	"github.com/mranandkumarsharma/forge/internal/domain"
)

// Input is one snapshot's observations.
type Input struct {
	Processes []domain.Process
	Listeners []domain.Listener
	Docker    *domain.Docker
	Projects  []domain.Project
	// Forwarders maps engine kind to the host process names that hold
	// published container ports (docker.Forwarders).
	Forwarders map[string][]string
}

// Graph is the result of correlation, with indexes for rules and views.
type Graph struct {
	Relationships []domain.Relationship

	// ProcessProject maps a process key to its project link.
	ProcessProject map[domain.ProcessKey]Link
	// ContainerProject maps a container ID to its project link.
	ContainerProject map[string]Link
	// PortContainer maps "proto:hostport" to the container publishing it.
	PortContainer map[string]domain.Container
	// ListenerContainer maps a listener key to the container it forwards to,
	// when the listener is held by the engine's forwarder.
	ListenerContainer map[string]domain.Container
	// Forwarders are the process names that hold container ports, for every
	// kind of engine.
	Forwarders map[string]bool
}

// Link is a project association with its confidence.
type Link struct {
	Root       string
	Confidence domain.Confidence
	Evidence   string
}

// ProcessRef returns the entity reference for a process.
func ProcessRef(p domain.Process) domain.EntityRef {
	return domain.EntityRef{Kind: domain.EntityProcess, Key: p.ProcessKey.String(), Label: fmt.Sprintf("%s (pid %d)", p.Name, p.PID)}
}

// ListenerKey identifies a listening socket.
func ListenerKey(l domain.Listener) string {
	return fmt.Sprintf("%s:%s:%d", l.Protocol, l.Address, l.Port)
}

// ListenerRef returns the entity reference for a listener.
func ListenerRef(l domain.Listener) domain.EntityRef {
	return domain.EntityRef{Kind: domain.EntityListener, Key: ListenerKey(l), Label: fmt.Sprintf("%s %s:%d", l.Protocol, l.Address, l.Port)}
}

// ContainerRef returns the entity reference for a container.
func ContainerRef(c domain.Container) domain.EntityRef {
	return domain.EntityRef{Kind: domain.EntityContainer, Key: c.ID, Label: "container " + c.Name}
}

// ProjectRef returns the entity reference for a project root.
func ProjectRef(root string) domain.EntityRef {
	return domain.EntityRef{Kind: domain.EntityProject, Key: root, Label: "project " + filepath.Base(root)}
}

// PortKey identifies a host port.
func PortKey(proto domain.Protocol, port int) string { return fmt.Sprintf("%s:%d", proto, port) }

// maxAncestors bounds the parent-process walk.
const maxAncestors = 8

// Build correlates one snapshot.
func Build(in Input) Graph {
	g := Graph{
		ProcessProject:    map[domain.ProcessKey]Link{},
		ContainerProject:  map[string]Link{},
		PortContainer:     map[string]domain.Container{},
		ListenerContainer: map[string]domain.Container{},
		Forwarders:        map[string]bool{},
	}
	for _, names := range in.Forwarders {
		for _, n := range names {
			g.Forwarders[n] = true
		}
	}
	procs := make(map[int]domain.Process, len(in.Processes))
	for _, p := range in.Processes {
		procs[p.PID] = p
	}
	roots := projectRoots(in.Projects)

	// Process -> project.
	for _, p := range in.Processes {
		if l, ok := directProjectLink(p, roots); ok {
			g.ProcessProject[p.ProcessKey] = l
		}
	}
	// Processes without a direct link inherit from the nearest linked
	// ancestor (e.g. a compiler or test binary started by a dev server).
	for _, p := range in.Processes {
		if _, ok := g.ProcessProject[p.ProcessKey]; ok {
			continue
		}
		cur := p
		for i := 0; i < maxAncestors; i++ {
			parent, ok := procs[cur.PPID]
			if !ok || parent.PID == cur.PID || parent.PID <= 1 {
				break
			}
			if l, ok := directProjectLink(parent, roots); ok {
				g.ProcessProject[p.ProcessKey] = Link{Root: l.Root, Confidence: domain.ConfidenceLow,
					Evidence: fmt.Sprintf("ancestor %s (pid %d): %s", parent.Name, parent.PID, l.Evidence)}
				break
			}
			cur = parent
		}
	}
	for _, p := range in.Processes {
		if l, ok := g.ProcessProject[p.ProcessKey]; ok {
			g.add(ProcessRef(p), ProjectRef(l.Root), "in_project", l.Confidence, l.Evidence)
		}
	}

	// Process -> listener.
	for _, l := range in.Listeners {
		if l.PID == nil {
			continue
		}
		if p, ok := procs[*l.PID]; ok {
			g.add(ProcessRef(p), ListenerRef(l), "owns", domain.ConfidenceHigh,
				fmt.Sprintf("socket table (%s) reports pid %d as owner", l.Source, p.PID))
		}
	}

	// Containers.
	if in.Docker != nil {
		forwarders := map[string]bool{}
		for _, n := range in.Forwarders[in.Docker.Engine.Kind] {
			forwarders[n] = true
		}
		for _, c := range in.Docker.Containers {
			if l, ok := containerProjectLink(c, roots); ok {
				g.ContainerProject[c.ID] = l
				g.add(ContainerRef(c), ProjectRef(l.Root), "in_project", l.Confidence, l.Evidence)
			}
			if c.State != "running" {
				continue
			}
			for _, b := range c.Ports {
				k := PortKey(b.Protocol, b.HostPort)
				if _, dup := g.PortContainer[k]; dup {
					continue // IPv4 and IPv6 bindings of the same port
				}
				g.PortContainer[k] = c
				g.add(ContainerRef(c), domain.EntityRef{Kind: domain.EntityPort, Key: k, Label: fmt.Sprintf("host port %d/%s", b.HostPort, b.Protocol)},
					"publishes", domain.ConfidenceHigh, fmt.Sprintf("engine reports binding %d->%d/%s", b.HostPort, b.ContainerPort, b.Protocol))
			}
		}
		// Host listener -> container, only when the port is published by a
		// running container AND the listener belongs to the engine's
		// forwarder. A forwarder name alone (e.g. "ssh") is not enough.
		for _, l := range in.Listeners {
			c, published := g.PortContainer[PortKey(l.Protocol, l.Port)]
			if !published || l.PID == nil {
				continue
			}
			p, ok := procs[*l.PID]
			if !ok || !forwarders[p.Name] {
				continue
			}
			g.ListenerContainer[ListenerKey(l)] = c
			g.add(ListenerRef(l), ContainerRef(c), "forwards", domain.ConfidenceHigh,
				fmt.Sprintf("held by %s engine forwarder %s (pid %d); container publishes host port %d", in.Docker.Engine.Kind, p.Name, p.PID, l.Port))
		}
	}

	sort.SliceStable(g.Relationships, func(i, j int) bool {
		a, b := g.Relationships[i], g.Relationships[j]
		if a.From.Kind != b.From.Kind {
			return a.From.Kind < b.From.Kind
		}
		return a.From.Key < b.From.Key
	})
	return g
}

func (g *Graph) add(from, to domain.EntityRef, rel string, c domain.Confidence, ev string) {
	g.Relationships = append(g.Relationships, domain.Relationship{From: from, To: to, Relation: rel, Confidence: c, Evidence: []string{ev}})
}

// rootSet finds the most specific project root containing a path by
// walking up the path's ancestors: O(path depth), not O(number of roots).
// Keys are both the configured path and its symlink-resolved form, because
// the kernel reports working directories and executables with symlinks
// resolved (on macOS /var and /tmp live under /private); values are the
// configured root, which is what the user recognizes.
type rootSet map[string]string

func projectRoots(ps []domain.Project) rootSet {
	rs := make(rootSet, 2*len(ps))
	for _, p := range ps {
		root := filepath.Clean(p.Root)
		rs[root] = root
		if real := Canonical(root); real != root {
			if _, taken := rs[real]; !taken {
				rs[real] = root
			}
		}
	}
	return rs
}

// Canonical resolves symlinks in path, or returns it cleaned if it cannot
// be resolved (for example, it no longer exists).
func Canonical(path string) string {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	return filepath.Clean(path)
}

func findRoot(path string, roots rootSet) (string, bool) {
	if len(roots) == 0 || !filepath.IsAbs(path) {
		return "", false
	}
	for p := filepath.Clean(path); ; {
		if root, ok := roots[p]; ok {
			return root, true
		}
		parent := filepath.Dir(p)
		if parent == p {
			return "", false
		}
		p = parent
	}
}

// directProjectLink links a process by its executable (high: a binary built
// inside the project) or working directory (medium: commonly, not always,
// the project the process serves).
func directProjectLink(p domain.Process, roots rootSet) (Link, bool) {
	if p.ExePath != nil {
		if r, ok := findRoot(*p.ExePath, roots); ok {
			return Link{Root: r, Confidence: domain.ConfidenceHigh, Evidence: "executable is inside the project: " + *p.ExePath}, true
		}
	}
	if p.Cwd != nil && *p.Cwd != "/" {
		if r, ok := findRoot(*p.Cwd, roots); ok {
			return Link{Root: r, Confidence: domain.ConfidenceMedium, Evidence: "working directory is inside the project: " + *p.Cwd}, true
		}
	}
	return Link{}, false
}

// containerProjectLink links a container by its Compose working directory
// (high) or a bind mount from inside the project (medium).
func containerProjectLink(c domain.Container, roots rootSet) (Link, bool) {
	if c.ComposeWorkingDir != "" {
		if r, ok := findRoot(c.ComposeWorkingDir, roots); ok {
			return Link{Root: r, Confidence: domain.ConfidenceHigh, Evidence: "compose project working directory: " + c.ComposeWorkingDir}, true
		}
	}
	for _, m := range c.Mounts {
		if m.Type != "bind" {
			continue
		}
		if r, ok := findRoot(m.Source, roots); ok {
			return Link{Root: r, Confidence: domain.ConfidenceMedium, Evidence: "bind mount from the project: " + m.Source}, true
		}
	}
	return Link{}, false
}
