package app

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/charmbracelet/x/term"

	"github.com/mranandkumarsharma/forge/internal/actions"
	"github.com/mranandkumarsharma/forge/internal/collectors/docker"
	"github.com/mranandkumarsharma/forge/internal/devenv"
	"github.com/mranandkumarsharma/forge/internal/domain"
	"github.com/mranandkumarsharma/forge/internal/engine"
	"github.com/mranandkumarsharma/forge/internal/live"
	"github.com/mranandkumarsharma/forge/internal/platform"
	"github.com/mranandkumarsharma/forge/internal/runner"
	"github.com/mranandkumarsharma/forge/internal/store"
)

func init() {
	commands["up"] = command{"Start this project's services from forge.yaml: forge up [service...]", runUp}
	commands["down"] = command{"Stop this project's services: forge down [service...]", runDown}
	commands["status"] = command{"Compare this project's services with forge.yaml", runStatus}
	commands["init"] = command{"Draft a forge.yaml from this project's files", runInit}
}

// parseMixed parses flags that may come before or after positional
// arguments, so `forge up web --yes` works.
func parseMixed(fs *flag.FlagSet, args []string) (rest []string, code int, ok bool) {
	for {
		if err := fs.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil, ExitOK, false
			}
			return nil, ExitUsage, false
		}
		if fs.NArg() == 0 {
			return rest, 0, true
		}
		rest, args = append(rest, fs.Arg(0)), fs.Args()[1:]
	}
}

func dirFlag(fs *flag.FlagSet) *string {
	return fs.String("C", "", "project `directory` (default: the project containing the current directory)")
}

// findProject returns the project root. A dir given by the user is used as
// is. Otherwise it is the nearest directory, from the current one up, with
// a forge.yaml or .git, so the search does not leave the Git repository;
// failing that, the current directory.
func findProject(dir string) (string, error) {
	given := dir != ""
	if !given {
		dir = "."
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	if abs, err = filepath.EvalSymlinks(abs); err != nil {
		return "", err
	}
	if info, err := os.Stat(abs); err != nil || !info.IsDir() {
		return "", fmt.Errorf("%s is not a directory", abs)
	}
	if given {
		return abs, nil
	}
	for d := abs; ; d = filepath.Dir(d) {
		for _, marker := range []string{devenv.FileName, ".git"} {
			if _, err := os.Stat(filepath.Join(d, marker)); err == nil {
				return d, nil
			}
		}
		if d == filepath.Dir(d) {
			return abs, nil
		}
	}
}

func newObserver(run *runner.Runner) devenv.Observer {
	return devenv.Observer{Registry: run, Group: func(pid int) int {
		g, err := syscall.Getpgid(pid)
		if err != nil {
			return 0
		}
		return g
	}}
}

func newEnvironments(st *store.Store, run *runner.Runner) *actions.Environments {
	return &actions.Environments{Observer: newObserver(run), Compose: actions.FindCompose,
		Record: func(ctx context.Context, root string) (string, error) {
			saved, isNew, err := saveState(ctx, st, newObserver(run), root, observe(ctx, root).Snap, "up", "")
			if err != nil {
				return "", err
			}
			if !isNew {
				return fmt.Sprintf("same as state %d", saved.ID), nil
			}
			return fmt.Sprintf("saved as state %d", saved.ID), nil
		}}
}

// observe collects what environment commands need. The project is given,
// so nothing is searched for on disk.
func observe(ctx context.Context, root string) engine.Analysis {
	snap := engine.Gather(ctx, "env", engine.Plan{Host: true, Processes: true, Ports: true, Docker: true})
	snap.Projects = []domain.Project{{Root: root}}
	return engine.Analysis{Snap: snap, Graph: engine.Correlate(snap)}
}

// envSession is what the environment commands share.
type envSession struct {
	*session
	root string
	run  *runner.Runner
}

func openEnv(ctx context.Context, env *Env, name, dir string) (*envSession, bool) {
	root, err := findProject(dir)
	if err != nil {
		fmt.Fprintf(env.Stderr, "forge %s: %v\n", name, err)
		return nil, false
	}
	paths, err := platform.ResolvePaths()
	if err != nil {
		fmt.Fprintf(env.Stderr, "forge %s: %v\n", name, err)
		return nil, false
	}
	s, ok := openSession(ctx, env, name)
	if !ok {
		return nil, false
	}
	return &envSession{session: s, root: root, run: newRunner(paths)}, true
}

func (s *envSession) planner() *actions.Planner {
	return &actions.Planner{Engine: actions.NewEngine(s.store), OS: actions.SystemOS{}, Docker: docker.NewControl(),
		ExitWait: 10 * time.Second, Starter: s.run, Env: newEnvironments(s.store, s.run)}
}

func runUp(ctx context.Context, env *Env, args []string) int {
	fs := newFlags(env, "up")
	dir := dirFlag(fs)
	yes := fs.Bool("yes", false, "start without asking; the plan is still printed")
	dry := fs.Bool("dry-run", false, "print the plan and stop")
	free := fs.Bool("free-ports", false, "stop whatever holds a port a service needs")
	services, code, ok := parseMixed(fs, args)
	if !ok {
		return code
	}
	return changeEnv(ctx, env, "up", *dir, *yes, *dry, actions.Request{Kind: actions.EnvUp, Services: services, FreePorts: *free})
}

func runDown(ctx context.Context, env *Env, args []string) int {
	fs := newFlags(env, "down")
	dir := dirFlag(fs)
	yes := fs.Bool("yes", false, "stop without asking; the plan is still printed")
	dry := fs.Bool("dry-run", false, "print the plan and stop")
	services, code, ok := parseMixed(fs, args)
	if !ok {
		return code
	}
	return changeEnv(ctx, env, "down", *dir, *yes, *dry, actions.Request{Kind: actions.EnvDown, Services: services})
}

func changeEnv(ctx context.Context, env *Env, name, dir string, yes, dry bool, req actions.Request) int {
	s, ok := openEnv(ctx, env, name, dir)
	if !ok {
		return ExitFailure
	}
	defer s.close()
	req.Project = s.root
	p := s.planner()
	plan, err := p.Preview(ctx, req, live.Result{Analysis: observe(ctx, s.root)})
	switch {
	case errors.Is(err, actions.ErrNothingToDo):
		fmt.Fprintln(env.Stdout, map[string]string{"up": "Everything is already running.", "down": "Nothing is running."}[name])
		return ExitOK
	case err != nil:
		envError(env, name, err)
		return ExitFailure
	}
	return confirmAndRun(ctx, env, name, p, plan, yes, dry)
}

func envError(env *Env, name string, err error) {
	fmt.Fprintf(env.Stderr, "forge %s: %s\n", name, strings.TrimPrefix(err.Error(), "refused: "))
	if errors.Is(err, devenv.ErrNoFile) {
		fmt.Fprintln(env.Stderr, "Run 'forge init' to draft one from this project's files.")
	}
}

// confirmAndRun shows a plan, asks, and executes it with live progress.
func confirmAndRun(ctx context.Context, env *Env, name string, p *actions.Planner, plan actions.Plan, yes, dry bool) int {
	w := env.Stdout
	fmt.Fprintf(w, "%s\n\n", plan.Title)
	for i, s := range plan.Steps {
		fmt.Fprintf(w, "  %d. %s\n", i+1, platform.RedactHome(s))
	}
	for _, warn := range plan.Warnings {
		fmt.Fprintf(w, "\n  ! %s\n", platform.RedactHome(warn))
	}
	fmt.Fprintln(w)
	if dry {
		return ExitOK
	}
	if !yes {
		if !term.IsTerminal(os.Stdin.Fd()) {
			fmt.Fprintf(env.Stderr, "forge %s: not a terminal, so nothing was changed. Add --yes to run this plan without asking.\n", name)
			return ExitUsage
		}
		fmt.Fprint(w, "Continue? [y/N] ")
		answer, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if a := strings.ToLower(strings.TrimSpace(answer)); err != nil || (a != "y" && a != "yes") {
			fmt.Fprintln(w, "Nothing was changed.")
			return ExitOK
		}
		fmt.Fprintln(w)
	}
	p.Progress = func(describe string, done *actions.StepResult) {
		if done == nil {
			fmt.Fprintf(w, "  … %s\n", platform.RedactHome(describe))
			return
		}
		printStep(w, *done)
	}
	res, err := p.Execute(ctx, plan.ID)
	if err != nil {
		fmt.Fprintf(env.Stderr, "forge %s: %v\n", name, err)
		return ExitFailure
	}
	if !res.OK {
		fmt.Fprintln(env.Stderr, "\nNot everything worked. Run 'forge status' to see what is running now.")
		return ExitFailure
	}
	return ExitOK
}

func printStep(w io.Writer, r actions.StepResult) {
	mark := "✓"
	if !r.OK {
		mark = "✕"
	}
	fmt.Fprintf(w, "    %s %s\n", mark, strings.ReplaceAll(strings.TrimRight(r.Detail, "\n"), "\n", "\n      "))
}

// StatusReport is the JSON shape of `forge status --json`.
type StatusReport struct {
	Root     string          `json:"root"`
	Name     string          `json:"name"`
	Up       bool            `json:"up"` // every service is running and healthy
	Services []devenv.Status `json:"services"`
}

func runStatus(ctx context.Context, env *Env, args []string) int {
	fs := newFlags(env, "status")
	dir := dirFlag(fs)
	asJSON := fs.Bool("json", false, "print JSON")
	if code, ok := parse(fs, args); !ok {
		return code
	}
	s, ok := openEnv(ctx, env, "status", *dir)
	if !ok {
		return ExitFailure
	}
	defer s.close()
	spec, err := devenv.Load(s.root)
	if err != nil {
		envError(env, "status", err)
		return ExitFailure
	}
	sts := newObserver(s.run).Evaluate(ctx, spec, observe(ctx, s.root).Snap)
	rep := StatusReport{Root: spec.Root, Name: spec.Name, Up: devenv.AllUp(sts), Services: sts}
	if *asJSON {
		if !emitJSON(env, "status", rep) {
			return ExitFailure
		}
	} else {
		fmt.Fprintf(env.Stdout, "%s  %s\n\n", rep.Name, platform.RedactHome(rep.Root))
		tw := table(env.Stdout)
		fmt.Fprintln(tw, "  SERVICE\tSTATE\tPORT\tDETAIL")
		for _, st := range sts {
			port := "-"
			if st.Port > 0 {
				port = fmt.Sprint(st.Port)
			}
			fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\n", st.Name, st.State, port, platform.RedactHome(st.Detail))
		}
		tw.Flush()
	}
	if !rep.Up {
		return ExitFindings
	}
	return ExitOK
}

func runInit(_ context.Context, env *Env, args []string) int {
	fs := newFlags(env, "init")
	dir := dirFlag(fs)
	write := fs.Bool("write", false, "save it as forge.yaml (never replaces an existing file)")
	if code, ok := parse(fs, args); !ok {
		return code
	}
	root, err := findProject(*dir)
	if err != nil {
		fmt.Fprintln(env.Stderr, "forge init:", err)
		return ExitFailure
	}
	data, err := devenv.Generate(root)
	if err != nil {
		fmt.Fprintln(env.Stderr, "forge init:", err)
		return ExitFailure
	}
	fmt.Fprint(env.Stdout, string(data))
	if !*write {
		fmt.Fprintln(env.Stderr, "\nNothing was written. Run 'forge init --write' to save this as forge.yaml.")
		return ExitOK
	}
	path, err := devenv.Write(root, data)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			err = fmt.Errorf("%s already exists and was not changed", path)
		}
		fmt.Fprintln(env.Stderr, "forge init:", err)
		return ExitFailure
	}
	fmt.Fprintf(env.Stderr, "\nSaved %s. Check it, then run 'forge up'.\n", platform.RedactHome(path))
	return ExitOK
}
