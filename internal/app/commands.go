package app

import (
	"context"
	"fmt"
	"strings"

	"github.com/mranandkumarsharma/forge/internal/engine"
	"github.com/mranandkumarsharma/forge/internal/output"
	"github.com/mranandkumarsharma/forge/internal/platform"
	"github.com/mranandkumarsharma/forge/internal/report"
)

func init() {
	commands["inspect"] = command{"Show host resources, top processes, listening ports, containers, and disks", runInspect}
	commands["ports"] = command{"Show listening ports and the processes that own them", runPorts}
	commands["disk"] = command{"Show mounted volumes and the size of monitored directories", runDisk}
	commands["docker"] = command{"Show the active Docker context, containers, images, and volumes", runDocker}
	commands["projects"] = command{"Show projects and what is running for each", runProjects}
}

// emitJSON prints v as the command's JSON document.
func emitJSON(env *Env, command string, v any) bool {
	if err := output.JSON(env.Stdout, command, v); err != nil {
		fmt.Fprintf(env.Stderr, "forge %s: %v\n", command, err)
		return false
	}
	return true
}

func runInspect(ctx context.Context, env *Env, args []string) int {
	fs := newFlags(env, "inspect")
	asJSON := fs.Bool("json", false, "print JSON")
	top := fs.Int("top", 5, "number of top processes to show")
	if code, ok := parse(fs, args); !ok {
		return code
	}
	if *top < 1 {
		fmt.Fprintln(env.Stderr, "forge inspect: -top must be at least 1")
		return ExitUsage
	}
	s, ok := openSession(ctx, env, "inspect")
	if !ok {
		return ExitFailure
	}
	defer s.close()

	snap := engine.Gather(ctx, "inspect", engine.Plan{Host: true, Processes: true, CPU: true, Ports: true, Mounts: true, Docker: true})
	g := engine.Correlate(snap)
	id, saved := s.save(ctx, env, "inspect", snap)
	rep := report.BuildInspect(snap, &g, id, *top)
	if *asJSON {
		if !emitJSON(env, "inspect", rep) {
			return ExitFailure
		}
		return exitFor(snap, saved)
	}

	w := env.Stdout
	if h := rep.Host; h != nil {
		fmt.Fprintf(w, "Host     macOS %s (%s), %d CPUs, CPU %s busy\n", h.OSVersion, h.Arch, h.CPUCount, fmtPct(h.CPUPercent))
		fmt.Fprintf(w, "Memory   %s total, %s available%s\n", humanBytes(int64(h.MemTotal)), fmtBytesPtr(h.MemAvailable), pressure(h.MemPressure))
	}
	fmt.Fprintf(w, "Processes %d\n", rep.ProcessCount)
	printProcesses(w, "Top by CPU (% of one core, over "+engine.CPUSample.String()+")", rep.TopCPU)
	printProcesses(w, "Top by memory (resident)", rep.TopMemory)
	fmt.Fprintln(w, "\nListening TCP ports")
	printListeners(w, rep.Listeners)
	if rep.Containers != nil {
		fmt.Fprintf(w, "\nRunning containers (%d)\n", len(rep.Containers))
		if len(rep.Containers) > 0 {
			printContainers(w, rep.Containers)
		}
	}
	fmt.Fprintln(w, "\nVolumes")
	printFilesystems(w, rep.Filesystems)
	printRuns(w, rep.Collectors)
	fmt.Fprintf(w, "\n%s = unknown. Snapshot %d saved.\n", unknownMark, id)
	return exitFor(snap, saved)
}

func runPorts(ctx context.Context, env *Env, args []string) int {
	fs := newFlags(env, "ports")
	asJSON := fs.Bool("json", false, "print JSON")
	udp := fs.Bool("udp", false, "include bound UDP sockets")
	port := fs.Int("port", 0, "show only this port")
	if code, ok := parse(fs, args); !ok {
		return code
	}
	if *port < 0 || *port > 65535 {
		fmt.Fprintln(env.Stderr, "forge ports: -port must be 1-65535")
		return ExitUsage
	}
	s, ok := openSession(ctx, env, "ports")
	if !ok {
		return ExitFailure
	}
	defer s.close()

	snap := engine.Gather(ctx, "ports", engine.Plan{Processes: true, Ports: true, Docker: true})
	g := engine.Correlate(snap)
	id, saved := s.save(ctx, env, "ports", snap)
	rep := report.BuildPorts(snap, &g, id, *udp, *port)
	if *asJSON {
		if !emitJSON(env, "ports", rep) {
			return ExitFailure
		}
		return exitFor(snap, saved)
	}
	if len(rep.Listeners) == 0 {
		if *port != 0 {
			fmt.Fprintf(env.Stdout, "Nothing is listening on port %d.\n", *port)
		} else {
			fmt.Fprintln(env.Stdout, "No listening sockets found.")
		}
	} else {
		printListeners(env.Stdout, rep.Listeners)
	}
	printRuns(env.Stdout, rep.Collectors)
	return exitFor(snap, saved)
}

func runDisk(ctx context.Context, env *Env, args []string) int {
	fs := newFlags(env, "disk")
	asJSON := fs.Bool("json", false, "print JSON")
	if code, ok := parse(fs, args); !ok {
		return code
	}
	s, ok := openSession(ctx, env, "disk")
	if !ok {
		return ExitFailure
	}
	defer s.close()

	var dirs []string
	for _, d := range s.cfg.MonitoredDirs {
		dirs = append(dirs, d.Path)
	}
	snap := engine.Gather(ctx, "disk", engine.Plan{Mounts: true, Dirs: dirs})
	id, saved := s.save(ctx, env, "disk", snap)
	rep := report.BuildDisk(snap, id)
	if *asJSON {
		if !emitJSON(env, "disk", rep) {
			return ExitFailure
		}
		return exitFor(snap, saved)
	}
	w := env.Stdout
	fmt.Fprintln(w, "Volumes")
	printFilesystems(w, rep.Filesystems)
	fmt.Fprintln(w, "  (APFS volumes in one container share free space.)")

	fmt.Fprintln(w, "\nMonitored directories")
	if len(dirs) == 0 {
		fmt.Fprintln(w, "  none configured; add monitored_dirs to the config file (see 'forge doctor')")
	} else {
		tw := table(w)
		fmt.Fprintln(tw, "  PATH\tALLOCATED\tFILES\tNOTE")
		for _, d := range rep.Directories {
			note := ""
			if !d.Complete {
				note = "lower bound"
			}
			fmt.Fprintf(tw, "  %s\t%s\t%d\t%s\n", platform.RedactHome(d.Path), humanBytes(int64(d.AllocatedBytes)), d.Files, note)
		}
		tw.Flush()
	}
	printRuns(w, rep.Collectors)
	return exitFor(snap, saved)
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

	snap := engine.Gather(ctx, "docker", engine.Plan{Docker: true})
	id, saved := s.save(ctx, env, "docker", snap)
	rep := report.BuildDocker(snap, id)
	if *asJSON {
		if !emitJSON(env, "docker", rep) {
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
		cs = report.RunningOnly(cs)
	}
	fmt.Fprintf(w, "\nContainers (%d)\n", len(cs))
	if len(cs) > 0 {
		printContainers(w, cs)
	}
	printRuns(w, rep.Collectors)
	return exitFor(snap, saved)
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

	opts := engine.ProjectOptions(s.cfg)
	snap := engine.Gather(ctx, "projects", engine.Plan{Projects: opts, Processes: true, Ports: true, Docker: true})
	g := engine.Correlate(snap)
	snap.Relationships = g.Relationships
	id, saved := s.save(ctx, env, "projects", snap)
	rep := report.BuildProjects(snap, g, id, opts.Roots, *active)
	if *asJSON {
		if !emitJSON(env, "projects", rep) {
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
	if len(rep.Projects) == 0 {
		if *active {
			fmt.Fprintln(w, "No project has running processes, listening ports, or containers.")
		} else {
			fmt.Fprintln(w, "No projects found. Add your code directories to projects.roots in the config file.")
		}
	} else {
		tw := table(w)
		fmt.Fprintln(tw, "  PROJECT\tPROCESSES\tPORTS\tCONTAINERS\tMARKERS")
		for _, v := range rep.Projects {
			fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\t%s\n", platform.RedactHome(v.Root), fmtLinked(v.Processes),
				fmtInts(v.Ports), orDash(strings.Join(v.Containers, ", ")), strings.Join(v.Markers, " "))
		}
		tw.Flush()
		fmt.Fprintf(w, "\n%d projects. Process links by working directory are medium confidence; see 'forge projects --json' for evidence.\n", len(rep.Projects))
	}
	printRuns(w, rep.Collectors)
	return exitFor(snap, saved)
}
