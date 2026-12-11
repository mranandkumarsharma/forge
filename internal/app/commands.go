package app

import (
	"context"
	"fmt"
	"time"

	"github.com/mranandkumarsharma/forge/internal/domain"
	"github.com/mranandkumarsharma/forge/internal/output"
	"github.com/mranandkumarsharma/forge/internal/platform"
	"github.com/mranandkumarsharma/forge/internal/store"
)

func init() {
	commands["inspect"] = command{"Show host resources, top processes, listening ports, and disks", runInspect}
	commands["ports"] = command{"Show listening ports and the processes that own them", runPorts}
	commands["disk"] = command{"Show mounted volumes and the size of monitored directories", runDisk}
}

// exitFor turns collection results into an exit code: failure if nothing
// was collected at all or the snapshot could not be saved.
func exitFor(snap store.Snapshot, saved bool) int {
	if !saved {
		return ExitFailure
	}
	for _, r := range snap.Runs {
		if r.Status != domain.RunFailed {
			return ExitOK
		}
	}
	return ExitFailure
}

// ---- inspect ----

// InspectReport is the JSON shape of `forge inspect --json`.
type InspectReport struct {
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

	snap := gather(ctx, "inspect", plan{host: true, processes: true, cpu: true, ports: true, mounts: true, docker: true})
	id, saved := s.save(ctx, env, "inspect", snap)

	names := userNames{}
	views := processViews(snap.Processes, names)
	var tcp []domain.Listener
	for _, l := range snap.Listeners {
		if l.Protocol == domain.TCP {
			tcp = append(tcp, l)
		}
	}
	rep := InspectReport{
		SnapshotID: id, TakenAt: snap.TakenAt, Host: snap.Host, ProcessCount: len(snap.Processes),
		TopCPU:      topBy(views, *top, byCPU),
		TopMemory:   topBy(views, *top, byRSS),
		Listeners:   listenerViews(tcp, processIndex(snap.Processes), names),
		Filesystems: snap.Filesystems,
		Collectors:  snap.Runs,
	}
	if snap.Docker != nil {
		rep.Containers = runningOnly(snap.Docker.Containers)
		if rep.Containers == nil {
			rep.Containers = []domain.Container{}
		}
	}
	if *asJSON {
		if err := output.JSON(env.Stdout, "inspect", rep); err != nil {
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
	printProcesses(w, "Top by CPU (% of one core, over "+cpuSample.String()+")", rep.TopCPU)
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

func pressure(p *int) string {
	if p == nil {
		return ""
	}
	switch *p {
	case 0, 1:
		return " (memory pressure normal)"
	case 2:
		return " (memory pressure: warning)"
	default:
		return " (memory pressure: critical)"
	}
}

// ---- ports ----

// PortsReport is the JSON shape of `forge ports --json`.
type PortsReport struct {
	SnapshotID int64                 `json:"snapshot_id"`
	TakenAt    time.Time             `json:"taken_at"`
	Listeners  []ListenerView        `json:"listeners"`
	Collectors []domain.CollectorRun `json:"collectors"`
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

	snap := gather(ctx, "ports", plan{processes: true, ports: true})
	id, saved := s.save(ctx, env, "ports", snap)

	var shown []domain.Listener
	for _, l := range snap.Listeners {
		if (l.Protocol == domain.TCP || *udp) && (*port == 0 || l.Port == *port) {
			shown = append(shown, l)
		}
	}
	rep := PortsReport{SnapshotID: id, TakenAt: snap.TakenAt, Collectors: snap.Runs,
		Listeners: listenerViews(shown, processIndex(snap.Processes), userNames{})}
	if *asJSON {
		if err := output.JSON(env.Stdout, "ports", rep); err != nil {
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

// ---- disk ----

// DiskReport is the JSON shape of `forge disk --json`.
type DiskReport struct {
	SnapshotID  int64                 `json:"snapshot_id"`
	TakenAt     time.Time             `json:"taken_at"`
	Filesystems []domain.Filesystem   `json:"filesystems"`
	Directories []domain.DirUsage     `json:"directories"`
	Collectors  []domain.CollectorRun `json:"collectors"`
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
	snap := gather(ctx, "disk", plan{mounts: true, dirs: dirs})
	id, saved := s.save(ctx, env, "disk", snap)

	rep := DiskReport{SnapshotID: id, TakenAt: snap.TakenAt, Filesystems: snap.Filesystems, Directories: snap.Dirs, Collectors: snap.Runs}
	if *asJSON {
		if err := output.JSON(env.Stdout, "disk", rep); err != nil {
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
