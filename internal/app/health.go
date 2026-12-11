package app

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/mranandkumarsharma/forge/internal/collectors/docker"
	"github.com/mranandkumarsharma/forge/internal/correlate"
	"github.com/mranandkumarsharma/forge/internal/domain"
	"github.com/mranandkumarsharma/forge/internal/output"
	"github.com/mranandkumarsharma/forge/internal/platform"
	"github.com/mranandkumarsharma/forge/internal/rules"
	"github.com/mranandkumarsharma/forge/internal/store"
)

func init() {
	commands["health"] = command{"Check the environment and report evidence-backed findings", runHealth}
	commands["explain"] = command{"Show the evidence behind a finding: forge explain <finding-id>", runExplain}
}

// analysis is a full collection plus correlation and rules.
type analysis struct {
	snap  store.Snapshot
	graph correlate.Graph
}

// analyze collects everything health needs, correlates, and evaluates rules.
// Results are attached to the snapshot; the caller saves it.
func analyze(ctx context.Context, s *session, command string) (analysis, error) {
	var dirs []string
	for _, d := range s.cfg.MonitoredDirs {
		dirs = append(dirs, d.Path)
	}
	snap := gather(ctx, command, plan{host: true, processes: true, ports: true, mounts: true, docker: true,
		dirs: dirs, projects: s.projectOptions()})

	prior := map[string]rules.PriorDir{}
	if len(dirs) > 0 {
		usage, at, err := s.store.PriorDirUsage(ctx, dirs, snap.TakenAt)
		if err != nil {
			return analysis{}, fmt.Errorf("reading previous measurements: %w", err)
		}
		for p, u := range usage {
			prior[p] = rules.PriorDir{Usage: u, TakenAt: at[p]}
		}
	}

	collected := map[string]bool{}
	for _, r := range snap.Runs {
		collected[r.Collector] = r.Status != domain.RunFailed
	}
	g := correlate.Build(correlate.Input{
		Processes: snap.Processes, Listeners: snap.Listeners, Docker: snap.Docker,
		Projects: snap.Projects, Forwarders: docker.Forwarders,
	})
	snap.Relationships = g.Relationships
	snap.Findings = rules.Evaluate(rules.Input{
		Host: snap.Host, Processes: snap.Processes, Listeners: snap.Listeners, Docker: snap.Docker,
		Filesystems: snap.Filesystems, Dirs: snap.Dirs, PriorDirs: prior, Graph: g,
		Expectations: s.cfg.Expectations, Monitored: s.cfg.MonitoredDirs, Collected: collected,
	})
	return analysis{snap: snap, graph: g}, nil
}

// HealthReport is the JSON shape of `forge health --json`.
type HealthReport struct {
	SnapshotID   int64                 `json:"snapshot_id"`
	TakenAt      time.Time             `json:"taken_at"`
	Findings     []domain.Finding      `json:"findings"`
	Expectations int                   `json:"expectations_configured"`
	Collectors   []domain.CollectorRun `json:"collectors"`
}

func runHealth(ctx context.Context, env *Env, args []string) int {
	fs := newFlags(env, "health")
	asJSON := fs.Bool("json", false, "print JSON")
	if code, ok := parse(fs, args); !ok {
		return code
	}
	s, ok := openSession(ctx, env, "health")
	if !ok {
		return ExitFailure
	}
	defer s.close()

	a, err := analyze(ctx, s, "health")
	if err != nil {
		fmt.Fprintln(env.Stderr, "forge health:", err)
		return ExitFailure
	}
	id, saved := s.save(ctx, env, "health", a.snap)
	rep := HealthReport{SnapshotID: id, TakenAt: a.snap.TakenAt, Findings: a.snap.Findings,
		Expectations: len(s.cfg.Expectations), Collectors: a.snap.Runs}
	if rep.Findings == nil {
		rep.Findings = []domain.Finding{}
	}

	if *asJSON {
		if err := output.JSON(env.Stdout, "health", rep); err != nil {
			return ExitFailure
		}
	} else {
		printHealth(env.Stdout, rep)
	}
	if code := exitFor(a.snap, saved); code != ExitOK {
		return code
	}
	for _, f := range rep.Findings {
		if f.Severity.Rank() >= domain.SeverityWarning.Rank() {
			return ExitFindings
		}
	}
	return ExitOK
}

func printHealth(w io.Writer, rep HealthReport) {
	counts := map[domain.Severity]int{}
	for _, f := range rep.Findings {
		counts[f.Severity]++
	}
	if len(rep.Findings) == 0 {
		fmt.Fprintln(w, "No problems found.")
	} else {
		fmt.Fprintf(w, "%d error(s), %d warning(s), %d note(s)\n", counts[domain.SeverityError], counts[domain.SeverityWarning], counts[domain.SeverityInfo])
		for _, f := range rep.Findings {
			fmt.Fprintf(w, "\n%-7s %s\n", strings.ToUpper(string(f.Severity)), f.Title)
			fmt.Fprintf(w, "        id: %s   confidence: %s\n", f.ID, f.Confidence)
			fmt.Fprintf(w, "        next: %s\n", f.NextStep)
		}
		fmt.Fprintln(w, "\nRun 'forge explain <id>' for the evidence behind a finding.")
	}
	if rep.Expectations == 0 {
		fmt.Fprintln(w, "\nNo expectations configured: Forge is not checking that your services are running.")
		fmt.Fprintln(w, "Add them under 'expectations' in the config file (see 'forge doctor' for its path).")
	}
	printRuns(w, rep.Collectors)
}

func runExplain(ctx context.Context, env *Env, args []string) int {
	fs := newFlags(env, "explain")
	asJSON := fs.Bool("json", false, "print JSON")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return ExitOK
		}
		return ExitUsage
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(env.Stderr, "usage: forge explain [--json] <finding-id>")
		return ExitUsage
	}
	paths, err := platform.ResolvePaths()
	if err != nil {
		fmt.Fprintln(env.Stderr, "forge explain:", err)
		return ExitFailure
	}
	st, err := store.Open(ctx, paths.Database)
	if err != nil {
		fmt.Fprintln(env.Stderr, "forge explain: opening database:", err)
		return ExitFailure
	}
	defer st.Close()

	id, err := st.ResolveFindingID(ctx, fs.Arg(0))
	if err != nil {
		fmt.Fprintln(env.Stderr, "forge explain:", err)
		if errors.Is(err, store.ErrNotFound) {
			fmt.Fprintln(env.Stderr, "Finding IDs come from 'forge health'.")
		}
		return ExitFailure
	}
	f, err := st.LatestFinding(ctx, id)
	if err != nil {
		fmt.Fprintln(env.Stderr, "forge explain:", err)
		return ExitFailure
	}
	if *asJSON {
		if err := output.JSON(env.Stdout, "explain", f); err != nil {
			return ExitFailure
		}
		return ExitOK
	}

	w := env.Stdout
	fmt.Fprintf(w, "%s\n\n", f.Title)
	fmt.Fprintf(w, "  Finding     %s\n", f.ID)
	fmt.Fprintf(w, "  Rule        %s\n", f.RuleID)
	fmt.Fprintf(w, "  Severity    %s\n", f.Severity)
	fmt.Fprintf(w, "  Confidence  %s\n", f.Confidence)
	fmt.Fprintf(w, "  Subject     %s\n", f.Subject.Label)
	fmt.Fprintf(w, "  Observed    %s (forge %s, snapshot %d)", f.TakenAt.Format(time.RFC1123), f.Command, f.SnapshotID)
	if f.Occurrences > 1 {
		fmt.Fprintf(w, "; seen in %d snapshots since %s", f.Occurrences, f.FirstSeen.Format(time.RFC1123))
	}
	fmt.Fprintf(w, "\n\nWhat this means\n  %s\n\nEvidence\n", f.Explanation)
	tw := table(w)
	for _, e := range f.Evidence {
		fmt.Fprintf(tw, "  %s\t%s\t(%s)\n", e.Label, platform.RedactHome(e.Value), e.Source)
	}
	tw.Flush()
	fmt.Fprintf(w, "\nNext step\n  %s\n", f.NextStep)
	if age := time.Since(f.TakenAt); age > 10*time.Minute {
		fmt.Fprintf(w, "\nThis was observed %s ago. Run 'forge health' to check whether it still applies.\n", age.Round(time.Minute))
	}
	return ExitOK
}

// ---- projects with correlation ----

// ProjectView is a project with what is running for it.
type ProjectView struct {
	domain.Project
	Processes  []LinkedProcess `json:"processes"`
	Ports      []int           `json:"ports"`
	Containers []string        `json:"containers"`
}

// LinkedProcess is a process linked to a project, with link confidence.
type LinkedProcess struct {
	PID        int               `json:"pid"`
	Name       string            `json:"name"`
	Confidence domain.Confidence `json:"confidence"`
	Evidence   string            `json:"evidence"`
}

func projectViews(snap store.Snapshot, g correlate.Graph) []ProjectView {
	byRoot := map[string]*ProjectView{}
	var out []*ProjectView
	for _, p := range snap.Projects {
		v := &ProjectView{Project: p, Processes: []LinkedProcess{}, Ports: []int{}, Containers: []string{}}
		byRoot[p.Root] = v
		out = append(out, v)
	}
	pidRoot := map[int]string{}
	for _, p := range snap.Processes {
		if l, ok := g.ProcessProject[p.ProcessKey]; ok {
			if v := byRoot[l.Root]; v != nil {
				v.Processes = append(v.Processes, LinkedProcess{PID: p.PID, Name: p.Name, Confidence: l.Confidence, Evidence: l.Evidence})
				pidRoot[p.PID] = l.Root
			}
		}
	}
	seenPort := map[string]bool{}
	addPort := func(root string, port int) {
		k := fmt.Sprint(root, port)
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
	res := make([]ProjectView, 0, len(out))
	for _, v := range out {
		sort.Ints(v.Ports)
		res = append(res, *v)
	}
	return res
}
