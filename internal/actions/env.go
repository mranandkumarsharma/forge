package actions

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/mranandkumarsharma/forge/internal/collectors/httpcheck"
	"github.com/mranandkumarsharma/forge/internal/correlate"
	"github.com/mranandkumarsharma/forge/internal/devenv"
	"github.com/mranandkumarsharma/forge/internal/discover"
	"github.com/mranandkumarsharma/forge/internal/live"
	"github.com/mranandkumarsharma/forge/internal/runner"
	"github.com/mranandkumarsharma/forge/internal/safefile"
)

// ErrNothingToDo means the environment is already in the requested state.
var ErrNothingToDo = fmt.Errorf("%w: nothing to do", ErrRefused)

// Environments lets a Planner bring forge.yaml environments up and down.
type Environments struct {
	Observer devenv.Observer
	// Compose returns the Compose command, e.g. ["docker", "compose"].
	Compose func(ctx context.Context) ([]string, error)
	// Record saves the project's state as known-good; nil disables it.
	Record func(ctx context.Context, root string) (string, error)
}

// FindCompose locates Docker Compose: the docker CLI plugin, or the
// standalone docker-compose command.
func FindCompose(ctx context.Context) ([]string, error) {
	if _, err := runner.LookPath("docker"); err == nil {
		if runner.Succeeds(ctx, "docker", "compose", "version") {
			return []string{"docker", "compose"}, nil
		}
	}
	if _, err := runner.LookPath("docker-compose"); err == nil {
		return []string{"docker-compose"}, nil
	}
	return nil, errors.New("Docker Compose is not installed (brew install docker-compose)")
}

func (p *Planner) loadEnv(req Request, res live.Result) (devenv.Spec, error) {
	if p.Env == nil || p.Starter == nil {
		return devenv.Spec{}, fmt.Errorf("%w: environments are not available", ErrRefused)
	}
	known := false
	for _, pr := range res.Snap.Projects {
		known = known || correlate.Canonical(pr.Root) == correlate.Canonical(req.Project)
	}
	if req.Project == "" || !known {
		return devenv.Spec{}, fmt.Errorf("%w: not a discovered project", ErrRefused)
	}
	spec, err := devenv.Load(req.Project)
	if err != nil {
		return spec, fmt.Errorf("%w: %w", ErrRefused, err)
	}
	return spec, nil
}

func byName(sts []devenv.Status) map[string]devenv.Status {
	m := make(map[string]devenv.Status, len(sts))
	for _, st := range sts {
		m[st.Name] = st
	}
	return m
}

// previewUp plans starting the services that are not running, dependencies
// first. A service whose dependency failed is skipped, not started.
func (p *Planner) previewUp(ctx context.Context, req Request, res live.Result) (Plan, error) {
	spec, err := p.loadEnv(req, res)
	if err != nil {
		return Plan{}, err
	}
	selected, err := spec.Select(req.Services, true)
	if err != nil {
		return Plan{}, fmt.Errorf("%w: %v", ErrRefused, err)
	}
	status := byName(p.Env.Observer.Evaluate(ctx, spec, res.Snap))
	needed := neededServices(selected, status, req.Services)
	if len(needed) == 0 {
		return Plan{}, ErrNothingToDo
	}

	var steps []step
	var warns, conflicts []string
	for _, svc := range selected {
		if st := status[svc.Name]; needed[svc.Name] && st.State == devenv.Conflict {
			if !req.FreePorts {
				conflicts = append(conflicts, fmt.Sprintf("%s cannot start: %s", svc.Name, st.Detail))
				continue
			}
			free, _, err := p.portSteps(svc.Port, res)
			if err != nil {
				return Plan{}, err
			}
			for _, st := range free {
				// One program can hold several of the ports: stop it once.
				if !slices.ContainsFunc(steps, func(s step) bool { return s.describe == st.describe }) {
					steps = append(steps, st)
				}
			}
			warns = append(warns, fmt.Sprintf("%s needs port %d, so what holds it now will be stopped.", svc.Name, svc.Port))
		}
	}
	if len(conflicts) > 0 {
		return Plan{}, fmt.Errorf("%w: %s. Stop it first, or use `forge up --free-ports` to stop it as part of starting", ErrRefused, strings.Join(conflicts, "; "))
	}

	var compose []string
	for _, svc := range selected {
		if svc.Compose == "" || !needed[svc.Name] {
			continue
		}
		if discover.ComposeFile(spec.WorkDir(svc)) == "" {
			return Plan{}, fmt.Errorf("%w: %s uses Compose, but there is no Compose file in %s", ErrRefused, svc.Name, spec.WorkDir(svc))
		}
		if res.Snap.Docker == nil {
			return Plan{}, fmt.Errorf("%w: %s runs in Docker, and Docker is not reachable. Start your Docker engine first", ErrRefused, svc.Name)
		}
		if compose == nil {
			if compose, err = p.Env.Compose(ctx); err != nil {
				return Plan{}, fmt.Errorf("%w: %v", ErrRefused, err)
			}
		}
	}

	failed := map[string]bool{} // shared by this plan's steps
	background := false
	for _, svc := range selected {
		if !needed[svc.Name] {
			continue
		}
		steps = append(steps, p.upStep(spec, svc, status[svc.Name], compose, failed))
		background = background || (svc.Run != "" && !svc.Once)
	}
	if background {
		warns = append(warns, "These keep running in the background after Forge closes. Stop them with `forge down`.")
	}
	// A complete, successful start is a state worth comparing against later.
	if p.Env.Record != nil && len(req.Services) == 0 {
		steps = append(steps, step{
			describe: "Save this as the last working state, for `forge diff`",
			verify: func(ctx context.Context) error {
				if len(failed) > 0 {
					return errors.New("not every service started")
				}
				return ctx.Err()
			},
			run: func(ctx context.Context) (string, error) { return p.Env.Record(ctx, spec.Root) },
		})
	}
	return p.register(EnvUp, "Start "+spec.Name, steps, warns)
}

// neededServices decides what `up` starts. Tasks run only when they matter:
// when something that depends on them starts, when they were asked for by
// name, or when nothing depends on them and anything starts.
func neededServices(selected []devenv.Service, status map[string]devenv.Status, named []string) map[string]bool {
	needed, hasDependents := map[string]bool{}, map[string]bool{}
	longRunning := false
	for _, svc := range selected {
		for _, d := range svc.DependsOn {
			hasDependents[d] = true
		}
		if !svc.Once {
			longRunning = true
			if status[svc.Name].State != devenv.Running {
				needed[svc.Name] = true
			}
		}
	}
	starting := len(needed) > 0
	for _, n := range named {
		for _, svc := range selected {
			if svc.Name == n && svc.Once {
				needed[n] = true
			}
		}
	}
	once := map[string]bool{}
	for _, svc := range selected {
		once[svc.Name] = svc.Once
	}
	// Reverse start order: a task's dependents are decided before it is.
	for i := len(selected) - 1; i >= 0; i-- {
		svc := selected[i]
		if svc.Once && !hasDependents[svc.Name] && (starting || !longRunning) {
			needed[svc.Name] = true
		}
		if needed[svc.Name] {
			for _, d := range svc.DependsOn {
				if once[d] {
					needed[d] = true
				}
			}
		}
	}
	return needed
}

func (p *Planner) upStep(spec devenv.Spec, svc devenv.Service, st devenv.Status, compose []string, failed map[string]bool) step {
	rn := spec.Runnable(svc, compose)
	where := filepath.Base(spec.Root)
	if svc.Dir != "" {
		where = filepath.Join(where, svc.Dir)
	}
	// Already running but not ready: starting a second copy would not help,
	// so wait for the one that exists.
	waitOnly := svc.Run != "" && st.State == devenv.Unhealthy

	desc := fmt.Sprintf("%s: run `%s` in %s", svc.Name, rn.Display, where)
	switch {
	case waitOnly:
		desc = fmt.Sprintf("%s: wait until it is ready (%s); it is not restarted", svc.Name, st.Detail)
	case svc.Once:
		desc += " and wait for it to finish"
	case svc.Compose != "":
		desc += " (Compose also starts what this service depends on there)"
	case svc.URL != "":
		desc += " and wait for " + svc.URL
	case svc.Port > 0:
		desc += fmt.Sprintf(" and wait for port %d", svc.Port)
	}
	return step{
		describe: desc,
		verify: func(ctx context.Context) error {
			err := ctx.Err()
			for _, d := range svc.DependsOn {
				if failed[d] {
					err = fmt.Errorf("%s did not start", d)
				}
			}
			if err == nil && !waitOnly {
				err = canStart(rn, svc)
			}
			if err != nil {
				failed[svc.Name] = true
			}
			return err
		},
		run: func(ctx context.Context) (string, error) {
			detail, err := p.bringUp(ctx, rn, svc, st, waitOnly)
			if err != nil {
				failed[svc.Name] = true
			}
			return detail, err
		},
	}
}

func canStart(rn discover.Runnable, svc devenv.Service) error {
	if info, err := os.Stat(rn.Dir); err != nil || !info.IsDir() {
		return fmt.Errorf("%s does not exist", rn.Dir)
	}
	// Compose decides itself whether its port needs binding again.
	if svc.Run != "" && svc.Port > 0 && portOpen(svc.Port) {
		return fmt.Errorf("port %d is in use now; run `forge status` to see by what", svc.Port)
	}
	_, err := runner.LookPath(rn.Argv[0])
	return err
}

func (p *Planner) bringUp(ctx context.Context, rn discover.Runnable, svc devenv.Service, st devenv.Status, waitOnly bool) (string, error) {
	begin := time.Now()
	started := runner.Started{}
	if waitOnly {
		if st.Started != nil {
			started = *st.Started
		}
	} else {
		var err error
		if started, err = p.Starter.Start(ctx, rn); err != nil {
			return "", err
		}
	}
	what := "started"
	switch {
	case svc.Once:
		return "finished in " + since(begin), nil
	case waitOnly:
		what = "ready"
	case started.PID > 0:
		what = fmt.Sprintf("started (PID %d)", started.PID)
	}
	if svc.URL == "" && (svc.Port == 0 || svc.Compose != "") {
		return what, nil // nothing more to wait for
	}
	if err := p.waitReady(ctx, svc, started); err != nil {
		return "", err
	}
	return fmt.Sprintf("%s, ready in %s", what, since(begin)), nil
}

func since(t time.Time) string { return time.Since(t).Round(100 * time.Millisecond).String() }

// waitReady polls until the service answers, its process exits, or its
// timeout passes.
func (p *Planner) waitReady(ctx context.Context, svc devenv.Service, started runner.Started) error {
	deadline := time.Now().Add(svc.Timeout())
	problem := ""
	for {
		if svc.URL != "" {
			cs, _, err := httpcheck.Check(ctx, []httpcheck.Target{{Name: svc.Name, URL: svc.URL}})
			switch {
			case err != nil:
				return err
			case cs[0].Healthy():
				return nil
			case cs[0].Error != "":
				problem = svc.URL + ": " + cs[0].Error
			default:
				problem = fmt.Sprintf("%s answered HTTP %d", svc.URL, cs[0].Status)
			}
		} else {
			if portOpen(svc.Port) {
				return nil
			}
			problem = fmt.Sprintf("nothing is listening on port %d", svc.Port)
		}
		if started.PID > 0 && started.StartMS > 0 {
			if got, _, _, err := p.OS.Identity(started.PID); err != nil || got != started.StartMS {
				return fmt.Errorf("it exited before it was ready. Last output:\n%s", runner.LastOutput(started.Log))
			}
		}
		if time.Now().After(deadline) {
			msg := fmt.Sprintf("not ready after %v: %s", svc.Timeout(), problem)
			if started.PID > 0 {
				msg += fmt.Sprintf(". It is still running (PID %d). Last output:\n%s", started.PID, runner.LastOutput(started.Log))
			}
			return errors.New(msg)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// portOpen reports whether something accepts TCP connections on this Mac's
// loopback addresses.
func portOpen(port int) bool {
	for _, host := range []string{"127.0.0.1", "::1"} {
		c, err := net.DialTimeout("tcp", net.JoinHostPort(host, strconv.Itoa(port)), 500*time.Millisecond)
		if err == nil {
			c.Close()
			return true
		}
	}
	return false
}

// previewDown plans stopping the environment's services, dependents first.
// Only services identified as this project's are touched; whatever else
// holds a declared port is left alone.
func (p *Planner) previewDown(ctx context.Context, req Request, res live.Result) (Plan, error) {
	spec, err := p.loadEnv(req, res)
	if err != nil {
		return Plan{}, err
	}
	selected, err := spec.Select(req.Services, false)
	if err != nil {
		return Plan{}, fmt.Errorf("%w: %v", ErrRefused, err)
	}
	status := byName(p.Env.Observer.Evaluate(ctx, spec, res.Snap))
	stopping := map[string]bool{}
	var steps []step
	var warns []string
	for i := len(selected) - 1; i >= 0; i-- {
		svc, st := selected[i], status[selected[i].Name]
		if st.Container != nil && st.Container.State == "running" {
			s := p.containerStep(*st.Container, "stop")
			s.describe = svc.Name + ": " + s.describe
			steps, stopping[svc.Name] = append(steps, s), true
			continue
		}
		if st.State == devenv.Unknown {
			warns = append(warns, fmt.Sprintf("%s is not stopped: %s.", svc.Name, st.Detail))
		}
		if st.Started != nil {
			s, err := p.groupStep(svc.Name, *st.Started)
			if err != nil {
				return Plan{}, err
			}
			steps, stopping[svc.Name] = append(steps, s), true
		}
		for _, proc := range st.Processes {
			if st.Started != nil && (proc.PID == st.Started.PID || (p.Env.Observer.Group != nil && p.Env.Observer.Group(proc.PID) == st.Started.PID)) {
				continue // stopped with its group
			}
			s, err := p.processStep(proc, syscall.SIGTERM, "Stop", spec.Root)
			if err != nil {
				warns = append(warns, fmt.Sprintf("%s is not stopped: %v.", svc.Name, err))
				continue
			}
			s.describe = svc.Name + ": " + s.describe
			steps, stopping[svc.Name] = append(steps, s), true
		}
	}
	for _, svc := range spec.Services {
		for _, d := range svc.DependsOn {
			if stopping[d] && !stopping[svc.Name] && status[svc.Name].State == devenv.Running {
				warns = append(warns, fmt.Sprintf("%s is still running and depends on %s.", svc.Name, d))
			}
		}
	}
	if len(steps) == 0 {
		if len(warns) > 0 {
			return Plan{}, fmt.Errorf("%w: %s", ErrRefused, strings.Join(warns, " "))
		}
		return Plan{}, ErrNothingToDo
	}
	return p.register(EnvDown, "Stop "+spec.Name, steps, warns)
}

// groupStep stops a service Forge started together with its children, such
// as the node process behind `npm run dev`. Forge starts every service as
// the leader of its own process group, so the group holds nothing else.
func (p *Planner) groupStep(name string, st runner.Started) (step, error) {
	self, parent, uid := p.OS.Self()
	if st.PID <= 1 || st.StartMS == 0 || st.PID == self || st.PID == parent {
		return step{}, fmt.Errorf("%w: Forge will not stop PID %d", ErrRefused, st.PID)
	}
	wait := p.ExitWait
	return step{
		describe: fmt.Sprintf("%s: Stop `%s` and its child processes (PID %d, started %s)", name, st.Display, st.PID, st.StartedAt.Format("Jan 2 15:04:05")),
		verify: func(context.Context) error {
			got, owner, _, err := p.OS.Identity(st.PID)
			switch {
			case err != nil:
				return fmt.Errorf("process %d is no longer running", st.PID)
			case got != st.StartMS || owner != uid:
				return fmt.Errorf("PID %d now belongs to a different process", st.PID)
			}
			return nil
		},
		run: func(ctx context.Context) (string, error) {
			if err := p.OS.Signal(-st.PID, syscall.SIGTERM); err != nil {
				return "", err
			}
			deadline := time.Now().Add(wait)
			for {
				// Signal 0 checks whether any member of the group is left.
				if p.OS.Signal(-st.PID, 0) != nil {
					return "exited", nil
				}
				if !time.Now().Before(deadline) {
					return "", fmt.Errorf("asked to stop, but still running after %v; see `forge status`", wait)
				}
				select {
				case <-ctx.Done():
					return "signal sent", nil
				case <-time.After(100 * time.Millisecond):
				}
			}
		},
	}, nil
}

// Repair is a fix for a problem `forge check` found.
type Repair struct {
	Dir string `json:"dir"`
	// Copy From to To, or run Argv. Paths are relative to Dir.
	From string   `json:"from,omitempty"`
	To   string   `json:"to,omitempty"`
	Argv []string `json:"argv,omitempty"`
}

// Describe says exactly what the repair does.
func (r Repair) Describe() string {
	if r.To != "" {
		return fmt.Sprintf("Copy %s to %s in %s", r.From, r.To, r.Dir)
	}
	return fmt.Sprintf("Run `%s` in %s", strings.Join(r.Argv, " "), r.Dir)
}

// PreviewRepairs plans repairs computed by Forge. It is not reachable
// through Preview, so API clients cannot supply commands.
func (p *Planner) PreviewRepairs(root string, repairs []Repair) (Plan, error) {
	var steps []step
	var warns []string
	for i, r := range repairs {
		if r.To != "" {
			from, to := filepath.Join(r.Dir, r.From), filepath.Join(r.Dir, r.To)
			steps = append(steps, step{
				describe: r.Describe(),
				verify: func(context.Context) error {
					if _, err := os.Lstat(to); err == nil {
						return fmt.Errorf("%s already exists", r.To)
					}
					return nil
				},
				run: func(context.Context) (string, error) {
					b, err := safefile.Read(from, 1<<20)
					if err != nil {
						return "", err
					}
					// O_EXCL: never replace a file. 0600: it will hold secrets.
					f, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
					if err != nil {
						return "", err
					}
					if _, err := f.Write(b); err != nil {
						f.Close()
						os.Remove(to) // half a file would look like a finished one
						return "", err
					}
					return "created; fill in the real values", f.Close()
				},
			})
			continue
		}
		display := strings.Join(r.Argv, " ")
		rn := discover.Runnable{ID: fmt.Sprintf("repair-%d", i), Project: root, Dir: r.Dir, Name: "repair", Kind: discover.KindTask,
			Argv: r.Argv, Display: display, Source: "forge check", Timeout: 15 * time.Minute}
		steps = append(steps, step{
			describe: r.Describe() + "; output to " + p.Starter.LogPath(rn),
			verify:   func(context.Context) error { _, err := runner.LookPath(r.Argv[0]); return err },
			run: func(ctx context.Context) (string, error) {
				begin := time.Now()
				if _, err := p.Starter.Start(ctx, rn); err != nil {
					return "", err
				}
				return "finished in " + since(begin), nil
			},
		})
		warns = append(warns, fmt.Sprintf("`%s` downloads packages and may run their install scripts.", display))
	}
	return p.register(ProjectRepair, "Fix "+filepath.Base(root), steps, warns)
}
