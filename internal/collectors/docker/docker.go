package docker

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/mranandkumarsharma/forge/internal/domain"
)

// Name is the collector's stable name.
const Name = "docker"

// Forwarders lists the host processes that hold a container's published
// ports for each engine kind. A host listener owned by one of these is the
// engine's port forwarder, not the containerized service.
var Forwarders = map[string][]string{
	"docker-desktop": {"com.docker.backend", "vpnkit-bridge"}, // from documentation; untested
	"colima":         {"ssh", "limactl"},                      // ssh confirmed on Colima 0.10.3
}

// Collector inspects the active Docker engine.
type Collector struct {
	resolve func() (Endpoint, error)
}

func New() *Collector { return &Collector{resolve: ResolveEndpoint} }

// API response shapes: only the fields Forge uses. Container environment
// variables are never decoded.
type apiVersion struct {
	Version    string `json:"Version"`
	APIVersion string `json:"ApiVersion"`
}

type apiInfo struct {
	OperatingSystem string `json:"OperatingSystem"`
	Name            string `json:"Name"`
}

type apiContainer struct {
	ID      string            `json:"Id"`
	Names   []string          `json:"Names"`
	Image   string            `json:"Image"`
	State   string            `json:"State"`
	Status  string            `json:"Status"`
	Created int64             `json:"Created"`
	Labels  map[string]string `json:"Labels"`
	Ports   []struct {
		IP          string `json:"IP"`
		PrivatePort int    `json:"PrivatePort"`
		PublicPort  int    `json:"PublicPort"`
		Type        string `json:"Type"`
	} `json:"Ports"`
	Mounts []struct {
		Type        string `json:"Type"`
		Name        string `json:"Name"`
		Source      string `json:"Source"`
		Destination string `json:"Destination"`
		RW          bool   `json:"RW"`
	} `json:"Mounts"`
}

type apiInspect struct {
	State struct {
		Health *struct {
			Status string `json:"Status"`
		} `json:"Health"`
	} `json:"State"`
}

type apiImage struct {
	ID       string   `json:"Id"`
	RepoTags []string `json:"RepoTags"`
	Size     int64    `json:"Size"`
	Created  int64    `json:"Created"`
}

type apiVolumes struct {
	Volumes []struct {
		Name   string            `json:"Name"`
		Driver string            `json:"Driver"`
		Labels map[string]string `json:"Labels"`
	} `json:"Volumes"`
}

const (
	labelProject    = "com.docker.compose.project"
	labelService    = "com.docker.compose.service"
	labelWorkingDir = "com.docker.compose.project.working_dir"
)

// Collect reads engine, containers, images, and volumes. An unreachable
// engine is an error wrapping domain.ErrUnavailable. Failures reading images
// or volumes, or a container's health, degrade to warnings.
func (c *Collector) Collect(ctx context.Context) (domain.Docker, []domain.Warning, error) {
	var d domain.Docker
	ep, err := c.resolve()
	if err != nil {
		return d, nil, err
	}
	d.Engine.Context, d.Engine.Endpoint = ep.Context, ep.Host
	sock, err := ep.socketPath()
	if err != nil {
		return d, nil, err
	}
	cl := newClient(sock)

	var v apiVersion
	if err := cl.get(ctx, "/version", &v); err != nil {
		return d, nil, fmt.Errorf("context %s (%s): %w%s", ep.Context, ep.Host, err, hint(sock))
	}
	d.Engine.Version, d.Engine.APIVersion = v.Version, v.APIVersion

	var warns []domain.Warning
	warn := func(format string, a ...any) {
		warns = append(warns, domain.Warning{Kind: domain.WarnUnavailable, Message: fmt.Sprintf(format, a...)})
	}

	var info apiInfo
	if err := cl.get(ctx, "/info", &info); err != nil {
		warn("engine info unavailable: %v", err)
	}
	d.Engine.OS = info.OperatingSystem
	d.Engine.Kind = engineKind(ep, info)

	var raw []apiContainer
	if err := cl.get(ctx, "/containers/json?all=1", &raw); err != nil {
		return d, nil, err
	}
	d.Containers = make([]domain.Container, len(raw))
	for i, r := range raw {
		d.Containers[i] = convertContainer(r)
	}
	if n := fillHealth(ctx, cl, d.Containers); n > 0 {
		warn("health unknown for %d running containers", n)
	}
	sort.Slice(d.Containers, func(i, j int) bool { return d.Containers[i].Name < d.Containers[j].Name })

	var imgs []apiImage
	if err := cl.get(ctx, "/images/json", &imgs); err != nil {
		warn("images unavailable: %v", err)
	}
	for _, im := range imgs {
		tags := im.RepoTags
		if len(tags) == 1 && tags[0] == "<none>:<none>" {
			tags = nil
		}
		d.Images = append(d.Images, domain.Image{ID: im.ID, Tags: tags, SizeBytes: uint64(max(im.Size, 0)), Created: time.Unix(im.Created, 0)})
	}
	sort.Slice(d.Images, func(i, j int) bool { return d.Images[i].SizeBytes > d.Images[j].SizeBytes })

	var vols apiVolumes
	if err := cl.get(ctx, "/volumes", &vols); err != nil {
		warn("volumes unavailable: %v", err)
	}
	for _, vo := range vols.Volumes {
		d.Volumes = append(d.Volumes, domain.Volume{Name: vo.Name, Driver: vo.Driver, ComposeProject: vo.Labels[labelProject]})
	}
	sort.Slice(d.Volumes, func(i, j int) bool { return d.Volumes[i].Name < d.Volumes[j].Name })
	return d, warns, nil
}

// hint suggests fixes when the active endpoint is down but another engine's
// socket exists, e.g. Colima running without a "colima" Docker context.
// Forge never switches contexts itself.
func hint(active string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	others := otherEngineSockets(home, active)
	if len(others) == 0 {
		return ""
	}
	return fmt.Sprintf("; an engine socket exists at %s but the active Docker context does not use it. "+
		"To use it: docker context create <name> --docker host=unix://%s && docker context use <name> (or set DOCKER_HOST)",
		others[0], others[0])
}

func engineKind(ep Endpoint, info apiInfo) string {
	switch {
	case strings.Contains(info.OperatingSystem, "Docker Desktop"):
		return "docker-desktop"
	case strings.HasPrefix(ep.Context, "colima") || strings.Contains(ep.Host, "/.colima/") || strings.HasPrefix(info.Name, "colima"):
		return "colima"
	default:
		return "other"
	}
}

func convertContainer(r apiContainer) domain.Container {
	c := domain.Container{
		ID: r.ID, Image: r.Image, State: r.State, Status: r.Status,
		Created:           time.Unix(r.Created, 0),
		ComposeProject:    r.Labels[labelProject],
		ComposeService:    r.Labels[labelService],
		ComposeWorkingDir: r.Labels[labelWorkingDir],
		Ports:             []domain.PortBinding{},
		Mounts:            []domain.Mount{},
	}
	if len(r.Names) > 0 {
		c.Name = strings.TrimPrefix(r.Names[0], "/")
	}
	seen := map[domain.PortBinding]bool{}
	for _, p := range r.Ports {
		if p.PublicPort == 0 {
			continue // exposed but not published
		}
		b := domain.PortBinding{HostIP: p.IP, HostPort: p.PublicPort, ContainerPort: p.PrivatePort, Protocol: domain.Protocol(p.Type)}
		if !seen[b] {
			seen[b] = true
			c.Ports = append(c.Ports, b)
		}
	}
	sort.Slice(c.Ports, func(i, j int) bool { return c.Ports[i].HostPort < c.Ports[j].HostPort })
	for _, m := range r.Mounts {
		src := m.Source
		if m.Type == "volume" && m.Name != "" {
			src = m.Name // the volume name, not its path inside the VM
		}
		c.Mounts = append(c.Mounts, domain.Mount{Type: m.Type, Source: src, Destination: m.Destination, ReadWrite: m.RW})
	}
	return c
}

// fillHealth inspects running containers for health-check status, at most
// four at a time. It returns how many could not be inspected.
func fillHealth(ctx context.Context, cl *client, cs []domain.Container) int {
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	var mu sync.Mutex
	failed := 0
	for i := range cs {
		if cs[i].State != "running" {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			var in apiInspect
			if err := cl.get(ctx, "/containers/"+url.PathEscape(cs[i].ID)+"/json", &in); err != nil {
				mu.Lock()
				failed++
				mu.Unlock()
				return
			}
			if in.State.Health != nil {
				h := in.State.Health.Status
				cs[i].Health = &h
			}
		}()
	}
	wg.Wait()
	return failed
}

// Probe resolves the active context and asks the engine for its version.
func Probe(ctx context.Context) (domain.DockerEngine, error) {
	var e domain.DockerEngine
	ep, err := ResolveEndpoint()
	if err != nil {
		return e, err
	}
	e.Context, e.Endpoint = ep.Context, ep.Host
	sock, err := ep.socketPath()
	if err != nil {
		return e, err
	}
	var v apiVersion
	if err := newClient(sock).get(ctx, "/version", &v); err != nil {
		return e, fmt.Errorf("%w%s", err, hint(sock))
	}
	e.Version, e.APIVersion = v.Version, v.APIVersion
	var info apiInfo
	_ = newClient(sock).get(ctx, "/info", &info) // kind detection only
	e.OS, e.Kind = info.OperatingSystem, engineKind(ep, info)
	return e, nil
}
