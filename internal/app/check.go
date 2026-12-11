package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/mranandkumarsharma/forge/internal/baseline"
	"github.com/mranandkumarsharma/forge/internal/devenv"
	"github.com/mranandkumarsharma/forge/internal/platform"
	"github.com/mranandkumarsharma/forge/internal/projcheck"
	"github.com/mranandkumarsharma/forge/internal/store"
)

func init() {
	commands["check"] = command{"Find what stops this project from running here", runCheck}
	commands["mark"] = command{"Save this project's current state as known-good", runMark}
	commands["diff"] = command{"Show what changed since this project last worked", runDiff}
}

func runCheck(ctx context.Context, env *Env, args []string) int {
	fs := newFlags(env, "check")
	dir := dirFlag(fs)
	asJSON := fs.Bool("json", false, "print JSON")
	fix := fs.Bool("fix", false, "offer to fix what Forge can, after a preview")
	yes := fs.Bool("yes", false, "with --fix: do not ask; the plan is still printed")
	if code, ok := parse(fs, args); !ok {
		return code
	}
	if *fix && *asJSON {
		fmt.Fprintln(env.Stderr, "forge check: --fix and --json cannot be combined")
		return ExitUsage
	}
	s, ok := openEnv(ctx, env, "check", *dir)
	if !ok {
		return ExitFailure
	}
	defer s.close()
	rep := projcheck.Run(ctx, projcheck.Input{Root: s.root, Snap: observe(ctx, s.root).Snap, Observer: newObserver(s.run)})
	if *asJSON {
		if !emitJSON(env, "check", rep) {
			return ExitFailure
		}
	} else {
		printCheck(env.Stdout, rep)
	}
	repairs := rep.Repairs()
	if *fix && len(repairs) > 0 {
		fmt.Fprintln(env.Stdout)
		p := s.planner()
		plan, err := p.PreviewRepairs(s.root, repairs)
		if err != nil {
			fmt.Fprintln(env.Stderr, "forge check:", err)
			return ExitFailure
		}
		return confirmAndRun(ctx, env, "check", p, plan, *yes, false)
	}
	if *fix {
		fmt.Fprintln(env.Stdout, "\nThere is nothing Forge can fix by itself.")
	} else if len(repairs) > 0 && !*asJSON {
		fmt.Fprintf(env.Stdout, "\nForge can fix %d of these: run 'forge check --fix'.\n", len(repairs))
	}
	if rep.Failures+rep.Warnings > 0 {
		return ExitFindings
	}
	return ExitOK
}

func printCheck(w io.Writer, rep projcheck.Report) {
	fmt.Fprintf(w, "%s  %s\n\n", rep.Name, platform.RedactHome(rep.Root))
	checks := append([]projcheck.Check{}, rep.Checks...)
	order := map[projcheck.Level]int{projcheck.Fail: 0, projcheck.Warn: 1, projcheck.Info: 2, projcheck.OK: 3}
	sort.SliceStable(checks, func(i, j int) bool { return order[checks[i].Level] < order[checks[j].Level] })
	for _, c := range checks {
		fmt.Fprintf(w, "  [%-4s] %s\n", c.Level, platform.RedactHome(c.Title))
		if c.Level == projcheck.OK {
			continue
		}
		for _, e := range c.Evidence {
			fmt.Fprintf(w, "           %s: %s (%s)\n", e.Label, platform.RedactHome(strings.ReplaceAll(e.Value, "\n", "; ")), platform.RedactHome(e.Source))
		}
		if c.Fix != "" {
			fmt.Fprintf(w, "           fix: %s\n", c.Fix)
		}
	}
	switch {
	case len(rep.Checks) == 0:
		fmt.Fprintln(w, "  Nothing here that Forge knows how to check.")
	case rep.Failures > 0:
		fmt.Fprintf(w, "\n%d problem(s) will stop this project from running; %d warning(s).\n", rep.Failures, rep.Warnings)
	case rep.Warnings > 0:
		fmt.Fprintf(w, "\nNothing blocks this project; %d warning(s).\n", rep.Warnings)
	default:
		fmt.Fprintln(w, "\nNo problems found.")
	}
	if !rep.HasFile {
		fmt.Fprintln(w, "No forge.yaml: ports and services are inferred from project files. 'forge init' drafts one.")
	}
}

// saveState captures and stores root's state. If it equals the newest
// saved one, that one is confirmed instead.
func saveState(ctx context.Context, st *store.Store, obs devenv.Observer, root string, snap store.Snapshot, source, note string) (store.ProjectState, bool, error) {
	cur := baseline.Capture(ctx, root, snap, obs, nil)
	if err := ctx.Err(); err != nil {
		return store.ProjectState{}, false, err // a cancelled capture is incomplete
	}
	all, err := st.ProjectStates(ctx, root)
	if err != nil {
		return store.ProjectState{}, false, err
	}
	now := time.Now()
	if len(all) > 0 {
		var last baseline.State
		if json.Unmarshal(all[0].State, &last) == nil && baseline.Equal(last, cur) {
			return all[0], false, st.ConfirmProjectState(ctx, all[0].ID, now, note)
		}
	}
	b, err := json.Marshal(cur)
	if err != nil {
		return store.ProjectState{}, false, err
	}
	p := store.ProjectState{Root: root, SavedAt: now, ConfirmedAt: now, Source: source, Note: note, State: b}
	p.ID, err = st.SaveProjectState(ctx, p)
	return p, true, err
}

func runMark(ctx context.Context, env *Env, args []string) int {
	fs := newFlags(env, "mark")
	dir := dirFlag(fs)
	note := fs.String("note", "", "a reminder of what worked")
	if code, ok := parse(fs, args); !ok {
		return code
	}
	s, ok := openEnv(ctx, env, "mark", *dir)
	if !ok {
		return ExitFailure
	}
	defer s.close()
	p, isNew, err := saveState(ctx, s.store, newObserver(s.run), s.root, observe(ctx, s.root).Snap, "mark", *note)
	if err != nil {
		fmt.Fprintln(env.Stderr, "forge mark:", err)
		return ExitFailure
	}
	if isNew {
		fmt.Fprintf(env.Stdout, "Saved state %d. Run 'forge diff' when something breaks.\n", p.ID)
	} else {
		fmt.Fprintf(env.Stdout, "Nothing changed since state %d; noted that it still works.\n", p.ID)
	}
	return ExitOK
}

// DiffReport is the JSON shape of `forge diff --json`.
type DiffReport struct {
	Root        string              `json:"root"`
	ComparedTo  *store.ProjectState `json:"compared_to"`
	Changes     []baseline.Change   `json:"changes"`
	NotCompared []string            `json:"not_compared"`
	// SameAsLatest is set when nothing differs from the newest saved state,
	// so an older one was compared instead.
	SameAsLatest bool `json:"same_as_latest"`
}

func runDiff(ctx context.Context, env *Env, args []string) int {
	fs := newFlags(env, "diff")
	dir := dirFlag(fs)
	asJSON := fs.Bool("json", false, "print JSON")
	list := fs.Bool("list", false, "list the saved states")
	since := fs.Int64("state", 0, "compare with this saved state `id` (default: the last one that differs)")
	fs.Bool("since-working", true, "compare with the last working state (the default)")
	if code, ok := parse(fs, args); !ok {
		return code
	}
	s, ok := openEnv(ctx, env, "diff", *dir)
	if !ok {
		return ExitFailure
	}
	defer s.close()
	fail := func(err error) int {
		fmt.Fprintln(env.Stderr, "forge diff:", err)
		return ExitFailure
	}
	all, err := s.store.ProjectStates(ctx, s.root)
	if err != nil {
		return fail(err)
	}
	if *list {
		if *asJSON {
			if !emitJSON(env, "diff-list", all) {
				return ExitFailure
			}
			return ExitOK
		}
		printStates(env.Stdout, all)
		return ExitOK
	}
	if *since != 0 {
		one, err := s.store.ProjectStateByID(ctx, s.root, *since)
		if err != nil {
			return fail(err)
		}
		all = []store.ProjectState{one}
	}
	if len(all) == 0 {
		return fail(fmt.Errorf("no saved state for %s yet. 'forge up' saves one when every service starts; 'forge mark' saves one now", platform.RedactHome(s.root)))
	}

	snap := observe(ctx, s.root).Snap
	rep := DiffReport{Root: s.root}
	for i := range all {
		var then baseline.State
		if err := json.Unmarshal(all[i].State, &then); err != nil {
			return fail(fmt.Errorf("saved state %d is unreadable: %w", all[i].ID, err))
		}
		var ports []string
		for p := range then.Ports {
			ports = append(ports, p)
		}
		now := baseline.Capture(ctx, s.root, snap, newObserver(s.run), ports)
		changes, skipped := baseline.Diff(then, now)
		if i == 0 || len(changes) > 0 {
			rep.ComparedTo, rep.Changes, rep.NotCompared = &all[i], changes, skipped
			rep.SameAsLatest = i > 0
			for j, c := range changes {
				if c.Kind == "git" && c.Subject == "commit" {
					changes[j].Detail = baseline.CommitsBetween(ctx, s.root, then.Git.Commit, now.Git.Commit)
				}
			}
		}
		if len(changes) > 0 {
			break
		}
	}
	if rep.Changes == nil {
		rep.Changes = []baseline.Change{}
	}
	if rep.NotCompared == nil {
		rep.NotCompared = []string{}
	}
	if *asJSON {
		if !emitJSON(env, "diff", rep) {
			return ExitFailure
		}
		return ExitOK
	}
	printDiff(env.Stdout, rep, all[0])
	return ExitOK
}

func describeState(p store.ProjectState) string {
	how := map[string]string{"up": "every service started", "mark": "marked by you"}[p.Source]
	out := fmt.Sprintf("state %d, %s (%s", p.ID, p.ConfirmedAt.Format("Mon 2 Jan 15:04"), how)
	if p.Note != "" {
		out += ": " + p.Note
	}
	return out + ")"
}

func printStates(w io.Writer, all []store.ProjectState) {
	if len(all) == 0 {
		fmt.Fprintln(w, "No saved states. 'forge up' saves one when every service starts; 'forge mark' saves one now.")
		return
	}
	for _, p := range all {
		fmt.Fprintln(w, " ", describeState(p))
	}
}

var changeHeading = map[string]string{"tool": "Tools", "container": "Containers", "port": "Ports", "service": "Services",
	"file": "Files", "env": "Env files", "git": "Git", "system": "System"}

func printDiff(w io.Writer, rep DiffReport, latest store.ProjectState) {
	if rep.SameAsLatest {
		fmt.Fprintf(w, "Nothing changed since %s.\nThe last difference is from an older state:\n\n", describeState(latest))
	}
	if len(rep.Changes) == 0 {
		fmt.Fprintf(w, "Nothing Forge records has changed since %s.\n", describeState(*rep.ComparedTo))
		fmt.Fprintln(w, "It does not read variable values or uncommitted code, so the cause may be there.")
	} else {
		fmt.Fprintf(w, "Changed since %s:\n", describeState(*rep.ComparedTo))
	}
	tw := table(w)
	kind := ""
	for _, c := range rep.Changes {
		if c.Kind != kind {
			kind = c.Kind
			tw.Flush()
			fmt.Fprintf(w, "\n%s\n", changeHeading[kind])
		}
		before, after := c.Before, c.After
		switch {
		case kind == "file" && before == "":
			before, after = "", "added"
		case kind == "file" && after == "":
			before, after = "", "removed"
		case kind == "file":
			before, after = "", "changed"
		case kind == "port":
			before, after = orText(before, "free"), orText(after, "free")
			if c.Detail != "" {
				before, c.Detail = c.Detail, ""
			}
		default:
			before, after = orText(before, "none"), orText(after, "none")
		}
		line := after
		if before != "" {
			line = before + " → " + after
		}
		if c.Detail != "" {
			line += "  (" + c.Detail + ")"
		}
		fmt.Fprintf(tw, "  %s\t%s\n", c.Subject, line)
	}
	tw.Flush()
	if len(rep.NotCompared) > 0 {
		var names []string
		for _, k := range rep.NotCompared {
			names = append(names, strings.ToLower(changeHeading[k]))
		}
		fmt.Fprintf(w, "\nNot compared, because they could not be observed both times: %s\n", strings.Join(names, ", "))
	}
}

func orText(s, alt string) string {
	if s == "" {
		return alt
	}
	return s
}
