package app

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/mranandkumarsharma/forge/internal/domain"
	"github.com/mranandkumarsharma/forge/internal/engine"
	"github.com/mranandkumarsharma/forge/internal/output"
	"github.com/mranandkumarsharma/forge/internal/platform"
	"github.com/mranandkumarsharma/forge/internal/report"
	"github.com/mranandkumarsharma/forge/internal/store"
)

func init() {
	commands["health"] = command{"Check the environment and report evidence-backed findings", runHealth}
	commands["explain"] = command{"Show the evidence behind a finding: forge explain <finding-id>", runExplain}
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

	a, err := engine.Analyze(ctx, s.cfg, s.store, "health", engine.Options{})
	if err != nil {
		fmt.Fprintln(env.Stderr, "forge health:", err)
		return ExitFailure
	}
	id, saved := s.save(ctx, env, "health", a.Snap)
	rep := report.BuildHealth(a.Snap, id, s.cfg)
	if *asJSON {
		if !emitJSON(env, "health", rep) {
			return ExitFailure
		}
	} else {
		printHealth(env.Stdout, rep)
	}
	if code := exitFor(a.Snap, saved); code != ExitOK {
		return code
	}
	if rep.HasProblems() {
		return ExitFindings
	}
	return ExitOK
}

func printHealth(w io.Writer, rep report.Health) {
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
