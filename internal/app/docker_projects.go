package app

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/mranandkumarsharma/forge/internal/collectors/docker"
	"github.com/mranandkumarsharma/forge/internal/correlate"
	"github.com/mranandkumarsharma/forge/internal/domain"
	"github.com/mranandkumarsharma/forge/internal/output"
	"github.com/mranandkumarsharma/forge/internal/platform"
)

func init() {
	commands["docker"] = command{"Show the active Docker context, containers, images, and volumes", runDocker}
	commands["projects"] = command{"Show projects discovered under the configured roots", runProjects}
}

// DockerReport is the JSON shape of `forge docker --json`. Docker is nil
// when the engine could not be reached; Collectors says why.
type DockerReport struct {
	SnapshotID int64                 `json:"snapshot_id"`
	TakenAt    time.Time             `json:"taken_at"`
	Docker     *domain.Docker        `json:"docker"`
	Collectors []domain.CollectorRun `json:"collectors"`
}

func runDocker(ctx context.Context, env *Env, args []string) int {
	fs := newFlags(env, "docker")
	asJSON := fs.Bool("json", false, "print JSON")
	running := fs.Bool("running", false, "show only running containers")
	if code, ok := parse(fs, args); !ok {
		return code
	}
	s, ok := openSession(ctx, env, "docker")
	if !ok {
		return ExitFailure
	}
	defer s.close()

	snap := gather(ctx, "docker", plan{docker: true})
	id, saved := s.save(ctx, env, "docker", snap)
	rep := DockerReport{SnapshotID: id, TakenAt: snap.TakenAt, Docker: snap.Docker, Collectors: snap.Runs}
	if *asJSON {
		if err := output.JSON(env.Stdout, "docker", rep); err != nil {
			return ExitFailure
		}
		return exitFor(snap, saved)
	}

	w := env.Stdout
	d := rep.Docker
	if d == nil {
		fmt.Fprintln(w, "Docker is not available.")
		printRuns(w, rep.Collectors)
		return exitFor(snap, saved)
	}
	e := d.Engine
	fmt.Fprintf(w, "Engine   %s %s (context %s, %s)\n", e.Kind, e.Version, e.Context, platform.RedactHome(strings.TrimPrefix(e.Endpoint, "unix://")))
	var imgBytes uint64
	for _, im := range d.Images {
		imgBytes += im.SizeBytes
	}
	fmt.Fprintf(w, "Images   %d (%s, shared layers counted per image)\n", len(d.Images), humanBytes(int64(imgBytes)))
	fmt.Fprintf(w, "Volumes  %d (sizes not measured)\n", len(d.Volumes))

	cs := d.Containers
	if *running {
		cs = runningOnly(cs)
	}
	fmt.Fprintf(w, "\nContainers (%d)\n", len(cs))
	if len(cs) > 0 {
		printContainers(w, cs)
	}
	printRuns(w, rep.Collectors)
	return exitFor(snap, saved)
}

func runningOnly(cs []domain.Container) []domain.Container {
	var out []domain.Container
	for _, c := range cs {
		if c.State == "running" {
			out = append(out, c)
		}
	}
	return out
}

func printContainers(w io.Writer, cs []domain.Container) {
	tw := table(w)
	fmt.Fprintln(tw, "  NAME\tSTATE\tHEALTH\tPORTS\tIMAGE\tCOMPOSE")
	for _, c := range cs {
		health := "-"
		if c.Health != nil {
			health = *c.Health
		}
		compose := "-"
		if c.ComposeProject != "" {
			compose = c.ComposeProject + "/" + c.ComposeService
		}
		fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\t%s\t%s\n", truncate(c.Name, 28), c.State, health, fmtBindings(c.Ports), truncate(c.Image, 32), compose)
	}
	tw.Flush()
}

// fmtBindings shows each host port once, e.g. "8080->80/tcp, 127.0.0.1:6379->6379/tcp".
func fmtBindings(ps []domain.PortBinding) string {
	if len(ps) == 0 {
		return "-"
	}
	seen := map[string]bool{}
	var parts []string
	for _, p := range ps {
		host := fmt.Sprint(p.HostPort)
		if p.HostIP != "" && p.HostIP != "0.0.0.0" && p.HostIP != "::" {
			host = p.HostIP + ":" + host
		}
		s := fmt.Sprintf("%s->%d/%s", host, p.ContainerPort, p.Protocol)
		if !seen[s] {
			seen[s] = true
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, ", ")
}

// ProjectsReport is the JSON shape of `forge projects --json`.
type ProjectsReport struct {
	SnapshotID int64                 `json:"snapshot_id"`
	TakenAt    time.Time             `json:"taken_at"`
	Roots      []string              `json:"roots"`
	Projects   []ProjectView         `json:"projects"`
	Collectors []domain.CollectorRun `json:"collectors"`
}

func runProjects(ctx context.Context, env *Env, args []string) int {
	fs := newFlags(env, "projects")
	asJSON := fs.Bool("json", false, "print JSON")
	active := fs.Bool("active", false, "show only projects with running processes, ports, or containers")
	if code, ok := parse(fs, args); !ok {
		return code
	}
	s, ok := openSession(ctx, env, "projects")
	if !ok {
		return ExitFailure
	}
	defer s.close()

	opts := s.projectOptions()
	snap := gather(ctx, "projects", plan{projects: opts, processes: true, ports: true, docker: true})
	g := correlate.Build(correlate.Input{Processes: snap.Processes, Listeners: snap.Listeners, Docker: snap.Docker,
		Projects: snap.Projects, Forwarders: docker.Forwarders})
	snap.Relationships = g.Relationships
	id, saved := s.save(ctx, env, "projects", snap)

	views := projectViews(snap, g)
	if *active {
		var keep []ProjectView
		for _, v := range views {
			if len(v.Processes)+len(v.Ports)+len(v.Containers) > 0 {
				keep = append(keep, v)
			}
		}
		views = keep
	}
	if views == nil {
		views = []ProjectView{}
	}
	rep := ProjectsReport{SnapshotID: id, TakenAt: snap.TakenAt, Roots: opts.Roots, Projects: views, Collectors: snap.Runs}
	if *asJSON {
		if err := output.JSON(env.Stdout, "projects", rep); err != nil {
			return ExitFailure
		}
		return exitFor(snap, saved)
	}
	w := env.Stdout
	var roots []string
	for _, r := range opts.Roots {
		roots = append(roots, platform.RedactHome(r))
	}
	fmt.Fprintf(w, "Searched %s (depth %d)\n\n", strings.Join(roots, ", "), s.cfg.Projects.MaxDepth)
	if len(views) == 0 {
		if *active {
			fmt.Fprintln(w, "No project has running processes, listening ports, or containers.")
		} else {
			fmt.Fprintln(w, "No projects found. Add your code directories to projects.roots in the config file.")
		}
	} else {
		tw := table(w)
		fmt.Fprintln(tw, "  PROJECT\tPROCESSES\tPORTS\tCONTAINERS\tMARKERS")
		for _, v := range views {
			fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\t%s\n", platform.RedactHome(v.Root), fmtLinked(v.Processes),
				fmtInts(v.Ports), orDash(strings.Join(v.Containers, ", ")), strings.Join(v.Markers, " "))
		}
		tw.Flush()
		fmt.Fprintf(w, "\n%d projects. Process links by working directory are medium confidence; see 'forge projects --json' for evidence.\n", len(views))
	}
	printRuns(w, rep.Collectors)
	return exitFor(snap, saved)
}

// fmtLinked summarizes linked processes, e.g. "node, esbuild (+3)".
func fmtLinked(ps []LinkedProcess) string {
	if len(ps) == 0 {
		return "-"
	}
	seen := map[string]bool{}
	var names []string
	for _, p := range ps {
		if !seen[p.Name] {
			seen[p.Name] = true
			names = append(names, p.Name)
		}
	}
	s := strings.Join(names[:min(len(names), 3)], ", ")
	if len(ps) > 3 {
		s += fmt.Sprintf(" (%d total)", len(ps))
	}
	return truncate(s, 40)
}

func fmtInts(xs []int) string {
	if len(xs) == 0 {
		return "-"
	}
	var parts []string
	for _, x := range xs {
		parts = append(parts, fmt.Sprint(x))
	}
	return strings.Join(parts, " ")
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// dockerCheck is the doctor line for Docker. An absent engine is a warning:
// Forge works without Docker.
func dockerCheck(ctx context.Context) Check {
	c := Check{Name: "docker"}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	e, err := docker.Probe(ctx)
	if err != nil {
		c.Status, c.Summary = CheckWarn, "not available; Docker features disabled"
		where := e.Context
		if e.Endpoint != "" {
			where += " (" + platform.RedactHome(strings.TrimPrefix(e.Endpoint, "unix://")) + ")"
		}
		if where != "" {
			c.Details = append(c.Details, "active context "+where)
		}
		c.Details = append(c.Details, err.Error())
		return c
	}
	c.Status = CheckOK
	c.Summary = fmt.Sprintf("%s %s, context %s", e.Kind, e.Version, e.Context)
	if e.Kind == "docker-desktop" {
		c.Details = append(c.Details, "Docker Desktop support is untested: please report problems")
	}
	return c
}
