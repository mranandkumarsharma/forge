// Package rules turns observations into deterministic, evidence-backed
// findings. A rule that lacks the data it needs produces nothing rather than
// guessing; the missing collector is reported separately.
package rules

import (
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/mranandkumarsharma/forge/internal/config"
	"github.com/mranandkumarsharma/forge/internal/correlate"
	"github.com/mranandkumarsharma/forge/internal/domain"
)

// PriorDir is a previous complete measurement of a monitored directory.
type PriorDir struct {
	Usage   domain.DirUsage
	TakenAt time.Time
}

// Input is everything rules may use.
type Input struct {
	Host         *domain.Host
	Processes    []domain.Process
	Listeners    []domain.Listener
	Docker       *domain.Docker
	Filesystems  []domain.Filesystem
	Dirs         []domain.DirUsage
	PriorDirs    map[string]PriorDir // by path
	Graph        correlate.Graph
	Expectations []config.Expectation
	Monitored    []config.MonitoredDir
	// Collected names the collectors that produced usable data this run.
	Collected map[string]bool
	// HTTPChecks are results for expectations with a health URL.
	HTTPChecks []domain.HTTPCheck
}

// Rule IDs. Stable: they are part of finding IDs.
const (
	RuleNotListening     = "expectation.not-listening"
	RuleUnexpectedOwner  = "expectation.unexpected-owner"
	RuleOwnerUnknown     = "expectation.owner-unknown"
	RuleContainerHealth  = "container.unhealthy"
	RuleContainerRestart = "container.restarting"
	RuleContainerExited  = "container.exited-with-error"
	RuleDiskLow          = "disk.low-space"
	RuleMemoryPressure   = "memory.pressure"
	RuleDirGrowth        = "directory.growth"
	RuleHTTPUnhealthy    = "expectation.unhealthy"
)

// Evaluate runs every rule and returns findings sorted by severity, then ID.
func Evaluate(in Input) []domain.Finding {
	var out []domain.Finding
	out = append(out, expectations(in)...)
	out = append(out, containers(in)...)
	out = append(out, disks(in)...)
	out = append(out, memory(in)...)
	out = append(out, dirGrowth(in)...)
	out = append(out, httpHealth(in)...)
	sort.SliceStable(out, func(i, j int) bool {
		if a, b := out[i].Severity.Rank(), out[j].Severity.Rank(); a != b {
			return a > b
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func finding(rule string, sev domain.Severity, subject domain.EntityRef, conf domain.Confidence, title, explanation, next string, ev ...domain.Evidence) domain.Finding {
	return domain.Finding{
		ID: domain.FindingID(rule, subject), RuleID: rule, Severity: sev, Subject: subject,
		Confidence: conf, Title: title, Explanation: explanation, NextStep: next, Evidence: ev,
	}
}

func ev(label, value, source string) domain.Evidence {
	return domain.Evidence{Label: label, Value: value, Source: source}
}

// ---- expectations ----

func expectations(in Input) []domain.Finding {
	if !in.Collected["ports"] || len(in.Expectations) == 0 {
		return nil
	}
	procs := map[int]domain.Process{}
	for _, p := range in.Processes {
		procs[p.PID] = p
	}
	var out []domain.Finding
	for _, e := range in.Expectations {
		subject := domain.EntityRef{Kind: domain.EntityPort, Key: correlate.PortKey(domain.TCP, e.Port), Label: fmt.Sprintf("%s (port %d)", e.Name, e.Port)}
		expected := ev("expectation", describeExpectation(e), "config")

		var ls []domain.Listener
		for _, l := range in.Listeners {
			if l.Protocol == domain.TCP && l.Port == e.Port {
				ls = append(ls, l)
			}
		}
		if len(ls) == 0 {
			evs := []domain.Evidence{expected, ev("listeners on port", "none", "ports")}
			if e.Owner == "docker" {
				evs = append(evs, dockerStateEvidence(in, e.Port)...)
			}
			out = append(out, finding(RuleNotListening, domain.SeverityWarning, subject, domain.ConfidenceHigh,
				fmt.Sprintf("%s is not listening on port %d", e.Name, e.Port),
				fmt.Sprintf("The configuration expects %s on TCP port %d, but no process is listening on it.", e.Name, e.Port),
				fmt.Sprintf("Start %s, or check its logs for why it exited. Verify with: forge ports --port %d", e.Name, e.Port),
				evs...))
			continue
		}

		for _, l := range ls {
			lref := correlate.ListenerRef(l)
			if l.PID == nil {
				out = append(out, finding(RuleOwnerUnknown, domain.SeverityInfo, subject, domain.ConfidenceLow,
					fmt.Sprintf("Owner of port %d (%s) is not visible", e.Port, e.Name),
					"Something is listening on the expected port, but Forge cannot see which process owns it, so it cannot confirm this is "+e.Name+".",
					"Run the forge binary directly from a terminal (see forge doctor), then re-run forge health.",
					expected, ev("listener", lref.Label, l.Source), ev("owner", "unknown (permission)", l.Source)))
				continue
			}
			p, known := procs[*l.PID]
			owner := fmt.Sprintf("pid %d", *l.PID)
			if known {
				owner = fmt.Sprintf("%s (pid %d)", p.Name, p.PID)
			}
			if problem, conf := ownerMismatch(in, e, l, p, known); problem != "" {
				evs := []domain.Evidence{expected, ev("listener", lref.Label, l.Source), ev("owner", owner, l.Source)}
				if known {
					if link, ok := in.Graph.ProcessProject[p.ProcessKey]; ok {
						evs = append(evs, ev("owner's project", link.Root+" ("+string(link.Confidence)+": "+link.Evidence+")", "correlation"))
					}
				}
				out = append(out, finding(RuleUnexpectedOwner, domain.SeverityWarning, subject, conf,
					fmt.Sprintf("Port %d is held by %s, not %s", e.Port, owner, e.Name),
					problem,
					fmt.Sprintf("Inspect the owner with: forge ports --port %d. Stop it yourself if it should not be running, then start %s.", e.Port, e.Name),
					evs...))
			}
		}
	}
	return out
}

func describeExpectation(e config.Expectation) string {
	s := fmt.Sprintf("%s on TCP %d", e.Name, e.Port)
	if e.Owner != "" {
		s += ", owner " + e.Owner
	}
	if e.Project != "" {
		s += ", project " + e.Project
	}
	return s
}

// ownerMismatch explains why listener l does not satisfy e, or returns "".
func ownerMismatch(in Input, e config.Expectation, l domain.Listener, p domain.Process, known bool) (string, domain.Confidence) {
	if e.Owner == "docker" {
		if _, ok := in.Graph.ListenerContainer[correlate.ListenerKey(l)]; ok {
			return "", ""
		}
		if !in.Collected["docker"] && (!known || in.Graph.Forwarders[p.Name]) {
			return "", "" // it can be the forwarder of a container Forge could not see
		}
		return fmt.Sprintf("The configuration expects a Docker container to publish port %d, but the listener is not the Docker engine's port forwarder for a running container.", e.Port), domain.ConfidenceHigh
	}
	if e.Owner != "" && known && !strings.EqualFold(p.Name, e.Owner) {
		return fmt.Sprintf("The configuration expects process %q on port %d, but the kernel reports %q as the owner.", e.Owner, e.Port, p.Name), domain.ConfidenceHigh
	}
	if e.Project != "" && known {
		link, ok := in.Graph.ProcessProject[p.ProcessKey]
		if !ok {
			return fmt.Sprintf("The configuration expects port %d to be served from project %s, but the owning process could not be linked to any project.", e.Port, e.Project), domain.ConfidenceMedium
		}
		if correlate.Canonical(link.Root) != correlate.Canonical(e.Project) {
			return fmt.Sprintf("The configuration expects port %d to be served from project %s, but the owning process belongs to %s.", e.Port, e.Project, link.Root), link.Confidence
		}
	}
	return "", ""
}

// dockerStateEvidence reports containers that would publish port if running.
func dockerStateEvidence(in Input, port int) []domain.Evidence {
	if in.Docker == nil {
		if !in.Collected["docker"] {
			return []domain.Evidence{ev("docker", "engine not reachable", "docker")}
		}
		return nil
	}
	var out []domain.Evidence
	for _, c := range in.Docker.Containers {
		for _, b := range c.Ports {
			if b.HostPort == port {
				out = append(out, ev("container", fmt.Sprintf("%s publishes %d but is %s (%s)", c.Name, port, c.State, c.Status), "docker"))
				break
			}
		}
	}
	return out
}

// ---- HTTP health ----

// httpHealth reports expectations whose health URL fails while their port is
// listening (a closed port is already expectation.not-listening).
func httpHealth(in Input) []domain.Finding {
	if !in.Collected["http"] {
		return nil
	}
	byName := map[string]config.Expectation{}
	for _, e := range in.Expectations {
		byName[e.Name] = e
	}
	listening := map[int]bool{}
	for _, l := range in.Listeners {
		if l.Protocol == domain.TCP {
			listening[l.Port] = true
		}
	}
	var out []domain.Finding
	for _, c := range in.HTTPChecks {
		e, ok := byName[c.Name]
		if !ok || c.Healthy() || (in.Collected["ports"] && !listening[e.Port]) {
			continue
		}
		sev, result := domain.SeverityWarning, fmt.Sprintf("HTTP %d", c.Status)
		if c.Error != "" {
			sev, result = domain.SeverityError, c.Error
		} else if c.Status >= 500 {
			sev = domain.SeverityError
		}
		subject := domain.EntityRef{Kind: domain.EntityPort, Key: correlate.PortKey(domain.TCP, e.Port), Label: fmt.Sprintf("%s (port %d)", e.Name, e.Port)}
		out = append(out, finding(RuleHTTPUnhealthy, sev, subject, domain.ConfidenceHigh,
			fmt.Sprintf("%s is listening but its health check fails (%s)", e.Name, result),
			"The port is open, so the process is running, but it does not answer its health URL successfully. It may have crashed internally, lost its database, or be stuck.",
			fmt.Sprintf("Open %s, and read the service's logs (Projects tab, Logs) for the error.", c.URL),
			ev("health url", c.URL, "config"), ev("result", result, "http"), ev("latency", fmt.Sprintf("%d ms", c.LatencyMS), "http")))
	}
	return out
}

// ---- containers ----

var exitedCode = regexp.MustCompile(`^Exited \((\d+)\)`)

func containers(in Input) []domain.Finding {
	if in.Docker == nil {
		return nil
	}
	var out []domain.Finding
	for _, c := range in.Docker.Containers {
		ref := correlate.ContainerRef(c)
		base := []domain.Evidence{ev("container", c.Name+" ("+shortID(c.ID)+")", "docker"), ev("image", c.Image, "docker"), ev("status", c.Status, "docker")}
		if link, ok := in.Graph.ContainerProject[c.ID]; ok {
			base = append(base, ev("project", link.Root, "correlation"))
		}
		switch {
		case c.Health != nil && *c.Health == "unhealthy":
			out = append(out, finding(RuleContainerHealth, domain.SeverityError, ref, domain.ConfidenceHigh,
				fmt.Sprintf("Container %s is unhealthy", c.Name),
				"The container is running but its health check is failing.",
				fmt.Sprintf("Check its health log: docker inspect --format '{{json .State.Health}}' %s", c.Name),
				append(base, ev("health", "unhealthy", "docker"))...))
		case c.State == "restarting":
			out = append(out, finding(RuleContainerRestart, domain.SeverityError, ref, domain.ConfidenceHigh,
				fmt.Sprintf("Container %s is restarting", c.Name),
				"The container keeps exiting and its restart policy keeps starting it again.",
				fmt.Sprintf("Read its recent output: docker logs --tail 50 %s", c.Name),
				base...))
		case c.State == "exited":
			m := exitedCode.FindStringSubmatch(c.Status)
			if m == nil {
				continue
			}
			code, _ := strconv.Atoi(m[1])
			if code == 0 {
				continue
			}
			out = append(out, finding(RuleContainerExited, domain.SeverityInfo, ref, domain.ConfidenceHigh,
				fmt.Sprintf("Container %s exited with code %d", c.Name, code),
				"The container stopped with a non-zero exit code, which usually means it failed.",
				fmt.Sprintf("Read its last output: docker logs --tail 50 %s", c.Name),
				append(base, ev("exit code", m[1], "docker status text"))...))
		}
	}
	return out
}

func shortID(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

// ---- disks ----

const (
	diskWarnFraction  = 0.10
	diskErrorFraction = 0.05
	diskErrorBytes    = 5 << 30
)

func disks(in Input) []domain.Finding {
	var out []domain.Finding
	for _, f := range in.Filesystems {
		if f.ReadOnly || f.TotalBytes == 0 {
			continue // the sealed system volume shares space with the data volume
		}
		frac := float64(f.AvailableBytes) / float64(f.TotalBytes)
		sev := domain.Severity("")
		switch {
		case frac < diskErrorFraction || frac < diskWarnFraction && f.AvailableBytes < diskErrorBytes:
			sev = domain.SeverityError
		case frac < diskWarnFraction:
			sev = domain.SeverityWarning
		default:
			continue
		}
		ref := domain.EntityRef{Kind: domain.EntityVolume, Key: f.MountPoint, Label: "volume " + f.MountPoint}
		out = append(out, finding(RuleDiskLow, sev, ref, domain.ConfidenceHigh,
			fmt.Sprintf("Low disk space on %s: %s free (%.0f%%)", f.MountPoint, bytes(f.AvailableBytes), frac*100),
			"Builds, containers, and databases fail in confusing ways when the disk fills up.",
			"Find what is large with: forge disk (add monitored_dirs for caches you suspect).",
			ev("available", bytes(f.AvailableBytes), "filesystems"), ev("total", bytes(f.TotalBytes), "filesystems"),
			ev("thresholds", fmt.Sprintf("warning below %.0f%% free; error below %.0f%%, or below %.0f%% with less than %s free", diskWarnFraction*100, diskErrorFraction*100, diskWarnFraction*100, bytes(diskErrorBytes)), "rule")))
	}
	return out
}

// ---- memory ----

func memory(in Input) []domain.Finding {
	h := in.Host
	if h == nil || h.MemPressure == nil || *h.MemPressure < 2 {
		return nil
	}
	sev, level := domain.SeverityWarning, "warning"
	if *h.MemPressure >= 4 {
		sev, level = domain.SeverityError, "critical"
	}
	evs := []domain.Evidence{ev("kernel memory pressure", level, "host (vm.memory_pressure)")}
	if h.MemAvailable != nil {
		evs = append(evs, ev("available", bytes(*h.MemAvailable)+" of "+bytes(h.MemTotal), "host (kern.memorystatus_level)"))
	}
	return []domain.Finding{finding(RuleMemoryPressure, sev, domain.EntityRef{Kind: domain.EntityHost, Key: "host", Label: "this Mac"}, domain.ConfidenceHigh,
		"Memory pressure is "+level,
		"The kernel reports memory pressure. Builds, containers, and editors slow down as the system compresses and swaps memory.",
		"See the largest processes with: forge inspect",
		evs...)}
}

// ---- directory growth ----

func dirGrowth(in Input) []domain.Finding {
	var out []domain.Finding
	cur := map[string]domain.DirUsage{}
	for _, d := range in.Dirs {
		cur[d.Path] = d
	}
	for _, m := range in.Monitored {
		now, ok1 := cur[m.Path]
		prev, ok2 := in.PriorDirs[m.Path]
		// Only complete measurements are compared: a lower bound proves nothing.
		if !ok1 || !ok2 || !now.Complete || !prev.Usage.Complete || now.AllocatedBytes <= prev.Usage.AllocatedBytes {
			continue
		}
		growth := now.AllocatedBytes - prev.Usage.AllocatedBytes
		if growth < uint64(m.GrowthThreshold) {
			continue
		}
		ref := domain.EntityRef{Kind: domain.EntityDirectory, Key: m.Path, Label: m.Path}
		out = append(out, finding(RuleDirGrowth, domain.SeverityWarning, ref, domain.ConfidenceHigh,
			fmt.Sprintf("%s grew by %s", filepath.Base(m.Path), bytes(growth)),
			fmt.Sprintf("The directory grew more than its configured threshold (%s) since the previous measurement.", m.GrowthThreshold),
			"Look inside it before deleting anything; caches can usually be cleared with their tool's own clean command.",
			ev("previous", fmt.Sprintf("%s at %s", bytes(prev.Usage.AllocatedBytes), prev.TakenAt.Format(time.RFC3339)), "directories"),
			ev("current", bytes(now.AllocatedBytes), "directories"),
			ev("threshold", m.GrowthThreshold.String(), "config")))
	}
	return out
}

func bytes(n uint64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := uint64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}
