// Package projcheck answers "what stops this project from running here?".
// It reads project files and current observations and never runs project
// code. Repairs it offers are executed only by internal/actions after the
// user confirms them.
package projcheck

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/mranandkumarsharma/forge/internal/actions"
	"github.com/mranandkumarsharma/forge/internal/correlate"
	"github.com/mranandkumarsharma/forge/internal/devenv"
	"github.com/mranandkumarsharma/forge/internal/discover"
	"github.com/mranandkumarsharma/forge/internal/domain"
	"github.com/mranandkumarsharma/forge/internal/runner"
	"github.com/mranandkumarsharma/forge/internal/store"
	"github.com/mranandkumarsharma/forge/internal/toolchain"
)

// Level is a check's outcome.
type Level string

const (
	OK   Level = "ok"
	Warn Level = "warn" // may cause trouble
	Fail Level = "fail" // the project is not expected to run
	Info Level = "info" // could not be decided, or just worth knowing
)

// Check is one thing examined, with the evidence for its outcome.
type Check struct {
	ID       string            `json:"id"` // e.g. "tool.node"
	Level    Level             `json:"level"`
	Title    string            `json:"title"`
	Evidence []domain.Evidence `json:"evidence"`
	Fix      string            `json:"fix,omitempty"`
	// Repair is set when `forge check --fix` can do it.
	Repair *actions.Repair `json:"repair,omitempty"`
}

// Report is everything examined for one project.
type Report struct {
	Root     string  `json:"root"`
	Name     string  `json:"name"`
	HasFile  bool    `json:"has_file"` // a forge.yaml exists
	Checks   []Check `json:"checks"`
	Failures int     `json:"failures"`
	Warnings int     `json:"warnings"`
}

// Input is what a check needs. Snap must include processes, ports, and Docker.
type Input struct {
	Root     string
	Snap     store.Snapshot
	Observer devenv.Observer
	// Compose and Find are replaced in tests.
	Compose func(ctx context.Context) ([]string, error)
	Find    func(ctx context.Context, tool, dir string) (toolchain.Installed, error)
}

type checker struct {
	Input
	out []Check
}

func (c *checker) add(ch Check) {
	if ch.Evidence == nil {
		ch.Evidence = []domain.Evidence{}
	}
	c.out = append(c.out, ch)
}

func ev(label, value, source string) domain.Evidence {
	return domain.Evidence{Label: label, Value: value, Source: source}
}

// Run examines a project.
func Run(ctx context.Context, in Input) Report {
	if in.Find == nil {
		in.Find = toolchain.Find
	}
	if in.Compose == nil {
		in.Compose = actions.FindCompose
	}
	in.Root = correlate.Canonical(in.Root) // as devenv.Load does
	c := &checker{Input: in}
	rep := Report{Root: in.Root, Name: filepath.Base(in.Root)}

	spec, err := devenv.Load(in.Root)
	dirs := []string{in.Root}
	var requires devenv.Requires
	switch {
	case err == nil:
		rep.HasFile, rep.Name = true, spec.Name
		dirs, requires = spec.Dirs(), spec.Requires
		c.add(Check{ID: "file", Level: OK, Title: fmt.Sprintf("%s is valid (services: %d)", devenv.FileName, len(spec.Services))})
	case !errors.Is(err, devenv.ErrNoFile):
		rep.HasFile = true
		c.add(Check{ID: "file", Level: Fail, Title: devenv.FileName + " is not valid",
			Evidence: []domain.Evidence{ev("error", err.Error(), devenv.FileName)}, Fix: "Correct the file."})
	}

	for _, dir := range dirs {
		rel, _ := filepath.Rel(in.Root, dir)
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			c.add(Check{ID: "dir:" + rel, Level: Fail, Title: rel + " does not exist",
				Evidence: []domain.Evidence{ev("dir", rel, devenv.FileName)}, Fix: "Correct dir in " + devenv.FileName + "."})
			continue
		}
		suffix := ""
		if rel != "." {
			suffix = ":" + rel
		}
		var tools map[string]string
		if dir == in.Root {
			tools = requires.Tools
		}
		c.tools(ctx, dir, suffix, tools)
		c.node(dir, suffix)
		c.env(dir, suffix)
	}
	c.requiredEnv(dirs, requires.Env)
	if err == nil {
		c.services(ctx, spec)
	} else {
		c.suggested(ctx)
	}

	rep.Checks = c.out
	for _, ch := range c.out {
		switch ch.Level {
		case Fail:
			rep.Failures++
		case Warn:
			rep.Warnings++
		}
	}
	return rep
}

func in(suffix string) string {
	if suffix == "" {
		return ""
	}
	return " in " + suffix[1:]
}

var installHint = map[string]string{
	"node":   "Install it with your version manager, for example: nvm install %[1]s && nvm use %[1]s",
	"python": "Install it, for example: pyenv install %s, then create the virtual environment with it.",
	"go":     "Install a newer Go from https://go.dev/dl or with: brew upgrade go",
	"ruby":   "Install it with your version manager, for example: rbenv install %s",
	"java":   "Install a matching JDK and make it the default java.",
}

func hint(tool, constraint string) string {
	h := installHint[tool]
	if strings.Contains(h, "%") {
		v := strings.TrimLeft(constraint, "v^~=")
		if strings.ContainsAny(v, "<>| *") {
			return fmt.Sprintf("Switch to a %s version that satisfies %s with your version manager.", tool, constraint)
		}
		return fmt.Sprintf(h, v)
	}
	return h
}

func (c *checker) tools(ctx context.Context, dir, suffix string, extra map[string]string) {
	reqs := toolchain.Requirements(dir)
	for tool, constraint := range extra {
		reqs = append(reqs, toolchain.Requirement{Tool: tool, Constraint: constraint, Source: devenv.FileName})
	}
	names := map[string]bool{}
	for _, t := range toolchain.Uses(dir) {
		names[t] = true
	}
	for t := range extra {
		names[t] = true
	}
	for _, tool := range toolchain.Names() {
		if !names[tool] {
			continue
		}
		ch := Check{ID: "tool." + tool + suffix, Level: OK}
		var mine []toolchain.Requirement
		for _, r := range reqs {
			if r.Tool == tool {
				mine = append(mine, r)
				ch.Evidence = append(ch.Evidence, ev("required", r.Constraint, r.Source))
			}
		}
		got, err := c.Find(ctx, tool, dir)
		if err != nil {
			ch.Level, ch.Title = Fail, fmt.Sprintf("%s is needed%s, but not available", tool, in(suffix))
			ch.Evidence = append(ch.Evidence, ev("installed", err.Error(), "PATH"))
			ch.Fix = "Install " + tool + "."
			if len(mine) > 0 {
				ch.Fix = hint(tool, mine[0].Constraint)
			}
			c.add(ch)
			continue
		}
		ch.Evidence = append(ch.Evidence, ev("installed", got.Version, got.Path))
		ch.Title = fmt.Sprintf("%s %s%s", tool, got.Version, in(suffix))
		for _, r := range mine {
			ok, known := toolchain.Satisfies(got.Version, r.Constraint)
			if ok && known {
				continue
			}
			level := Fail
			switch {
			case !known:
				level = Info
			case r.Pin && sameRelease(tool, got.Version, r.Constraint):
				level = Warn // right release line, different patch
			case r.Source == "go.mod":
				level = Warn // Go can download the toolchain itself
			}
			if rank(level) <= rank(ch.Level) {
				continue
			}
			ch.Level = level
			if known {
				ch.Title = fmt.Sprintf("%s %s is installed%s, but %s asks for %s", tool, got.Version, in(suffix), r.Source, r.Constraint)
				ch.Fix = hint(tool, r.Constraint)
			} else {
				ch.Title = fmt.Sprintf("%s %s%s; Forge cannot compare it with %q", tool, got.Version, in(suffix), r.Constraint)
			}
		}
		c.add(ch)
	}
}

func rank(l Level) int { return map[Level]int{OK: 0, Info: 1, Warn: 2, Fail: 3}[l] }

// sameRelease compares the components that mark a compatible release:
// the major version for Node and Java, major.minor for the others.
func sameRelease(tool, have, want string) bool {
	n := 2
	if tool == "node" || tool == "java" {
		n = 1
	}
	parts := strings.SplitN(strings.TrimPrefix(want, "v"), ".", n+1)
	ok, known := toolchain.Satisfies(have, strings.Join(parts[:min(n, len(parts))], "."))
	return ok && known
}

func exists(parts ...string) bool {
	_, err := os.Stat(filepath.Join(parts...))
	return err == nil
}

// node checks the package manager and installed packages.
func (c *checker) node(dir, suffix string) {
	pkg, ok := readPackage(filepath.Join(dir, "package.json"))
	if !ok {
		return
	}
	pm := discover.PackageManager(dir)
	if _, err := runner.LookPath(pm); err != nil {
		c.add(Check{ID: "package-manager" + suffix, Level: Fail, Title: fmt.Sprintf("%s is needed%s, but not installed", pm, in(suffix)),
			Evidence: []domain.Evidence{ev("lockfile", lockfile(dir), dir)}, Fix: fmt.Sprintf("Install %s, for example: npm install -g %s", pm, pm)})
	}
	if len(pkg.Dependencies)+len(pkg.DevDependencies) == 0 {
		return
	}
	lock := lockfile(dir)
	install := map[string][]string{"npm": {"npm", "ci"}, "pnpm": {"pnpm", "install", "--frozen-lockfile"}, "yarn": {"yarn", "install"}, "bun": {"bun", "install"}}[pm]
	if lock == "" {
		install = []string{"npm", "install"}
	}
	ch := Check{ID: "dependencies" + suffix, Level: OK, Title: "Packages are installed" + in(suffix)}

	var lockData npmLock
	npm := lock == "package-lock.json" && readJSON(filepath.Join(dir, lock), &lockData) && len(lockData.Packages) > 0
	if npm {
		if drift := lockDrift(pkg, lockData); len(drift) > 0 {
			install = []string{"npm", "install"} // npm ci refuses a stale lockfile
			c.add(Check{ID: "lockfile" + suffix, Level: Warn, Title: "package-lock.json does not match package.json" + in(suffix),
				Evidence: []domain.Evidence{ev("differs", list(drift), "package.json, package-lock.json")},
				Fix:      "Run npm install and commit the updated package-lock.json."})
		}
	}
	repair := &actions.Repair{Dir: dir, Argv: install}
	switch {
	case exists(dir, "node_modules") || exists(dir, ".pnp.cjs"):
		var installed npmLock
		if npm && readJSON(filepath.Join(dir, "node_modules", ".package-lock.json"), &installed) {
			if stale := staleInstall(lockData, installed); len(stale) > 0 {
				ch.Level, ch.Title = Warn, fmt.Sprintf("Installed packages are out of date%s (%d differ from package-lock.json)", in(suffix), len(stale))
				ch.Evidence = []domain.Evidence{ev("differs", list(stale), "node_modules/.package-lock.json")}
				ch.Fix, ch.Repair = "Run "+strings.Join(install, " "), repair
			}
		}
	case lock == "" && hoisted(dir):
		ch.Title = "Packages are installed in a parent directory" + in(suffix)
	default:
		ch.Level, ch.Title = Fail, "Packages are not installed"+in(suffix)
		ch.Evidence = []domain.Evidence{ev("missing", "node_modules", dir)}
		ch.Fix, ch.Repair = "Run "+strings.Join(install, " "), repair
	}
	c.add(ch)
}

func hoisted(dir string) bool {
	for i := 0; i < 4; i++ {
		dir = filepath.Dir(dir)
		if exists(dir, "node_modules") && exists(dir, "package.json") {
			return true
		}
	}
	return false
}

func lockfile(dir string) string {
	for _, f := range []string{"pnpm-lock.yaml", "yarn.lock", "bun.lockb", "bun.lock", "package-lock.json"} {
		if exists(dir, f) {
			return f
		}
	}
	return ""
}

func list(names []string) string {
	if len(names) > 5 {
		return fmt.Sprintf("%s and %d more", strings.Join(names[:5], ", "), len(names)-5)
	}
	return strings.Join(names, ", ")
}

// env compares .env with its committed example. Only names are read.
func (c *checker) env(dir, suffix string) {
	example := ""
	for _, f := range []string{".env.example", ".env.sample", ".env.template", ".env.dist"} {
		if exists(dir, f) {
			example = f
			break
		}
	}
	if example == "" {
		return
	}
	want, err := EnvNames(filepath.Join(dir, example))
	if err != nil || len(want) == 0 {
		return
	}
	have := localEnv(dir)
	ch := Check{ID: "env" + suffix, Level: OK, Title: fmt.Sprintf("Every variable in %s is defined%s", example, in(suffix))}
	var missing []string
	for name := range want {
		if _, ok := have[name]; !ok {
			missing = append(missing, name)
		}
	}
	sort.Strings(missing)
	switch {
	case len(have) == 0 && !exists(dir, ".env"):
		ch.Level, ch.Title = Fail, "There is no .env file"+in(suffix)
		ch.Evidence = []domain.Evidence{ev("expected variables", list(missing), example)}
		ch.Fix = fmt.Sprintf("Copy %s to .env and fill in the real values.", example)
		ch.Repair = &actions.Repair{Dir: dir, From: example, To: ".env"}
	case len(missing) > 0:
		ch.Level, ch.Title = Warn, fmt.Sprintf("%d variable(s) from %s are not in .env%s", len(missing), example, in(suffix))
		ch.Evidence = []domain.Evidence{ev("missing", list(missing), example)}
		ch.Fix = "Add them to .env."
	}
	c.add(ch)
}

func localEnv(dir string) map[string]bool {
	have := map[string]bool{}
	for _, f := range EnvFiles {
		names, err := EnvNames(filepath.Join(dir, f))
		if err != nil {
			continue
		}
		for n, set := range names {
			have[n] = have[n] || set
		}
	}
	return have
}

// requiredEnv checks requires.env: each name must have a value in an env
// file or in Forge's own environment.
func (c *checker) requiredEnv(dirs, names []string) {
	if len(names) == 0 {
		return
	}
	var missing []string
	for _, n := range names {
		_, found := os.LookupEnv(n)
		for _, d := range dirs {
			found = found || localEnv(d)[n]
		}
		if !found {
			missing = append(missing, n)
		}
	}
	if len(missing) == 0 {
		c.add(Check{ID: "env.required", Level: OK, Title: "Required variables are set"})
		return
	}
	c.add(Check{ID: "env.required", Level: Fail, Title: "Required variables have no value: " + list(missing),
		Evidence: []domain.Evidence{ev("required", list(names), devenv.FileName)}, Fix: "Set them in .env."})
}

func (c *checker) docker(ctx context.Context, why string) bool {
	if _, err := c.Compose(ctx); err != nil {
		c.add(Check{ID: "docker.compose", Level: Fail, Title: "Docker Compose is not installed",
			Evidence: []domain.Evidence{ev("needed by", why, "project files")}, Fix: "Install it, for example: brew install docker-compose"})
	}
	if c.Snap.Docker == nil {
		reason := "no engine answered"
		for _, r := range c.Snap.Runs {
			if r.Collector == "docker" && r.Error != "" {
				reason = r.Error
			}
		}
		c.add(Check{ID: "docker.engine", Level: Fail, Title: "Docker is not running",
			Evidence: []domain.Evidence{ev("needed by", why, "project files"), ev("engine", reason, "docker")},
			Fix:      "Start your Docker engine, for example: colima start, or open Docker Desktop."})
		return false
	}
	return true
}

func (c *checker) services(ctx context.Context, spec devenv.Spec) {
	var composed []string
	for _, svc := range spec.Services {
		if svc.Compose != "" {
			composed = append(composed, svc.Name)
			if discover.ComposeFile(spec.WorkDir(svc)) == "" {
				c.add(Check{ID: "compose-file:" + svc.Name, Level: Fail, Title: svc.Name + " uses Compose, but there is no Compose file",
					Evidence: []domain.Evidence{ev("looked in", spec.WorkDir(svc), devenv.FileName)}, Fix: "Add the Compose file or correct dir."})
			}
		}
	}
	dockerUp := len(composed) == 0 || c.docker(ctx, strings.Join(composed, ", "))
	for _, st := range c.Observer.Evaluate(ctx, spec, c.Snap) {
		ch := Check{ID: "service:" + st.Name, Evidence: []domain.Evidence{ev("state", string(st.State), "observed")}}
		if st.Detail != "" {
			ch.Evidence = append(ch.Evidence, ev("detail", st.Detail, "observed"))
		}
		switch st.State {
		case devenv.Running:
			ch.Level, ch.Title = OK, st.Name+" is running"
		case devenv.Stopped:
			ch.Level, ch.Title, ch.Fix = Info, st.Name+" is not running", "Run forge up"
		case devenv.Unhealthy:
			ch.Level, ch.Title, ch.Fix = Warn, fmt.Sprintf("%s is not healthy: %s", st.Name, st.Detail), "See its output with L in forge top, or run forge down and forge up."
		case devenv.Conflict:
			ch.Level, ch.Title, ch.Fix = Fail, fmt.Sprintf("%s cannot start: %s", st.Name, st.Detail), "Run forge up --free-ports to stop it after a preview."
		case devenv.Unknown:
			if st.Kind == discover.KindCompose && !dockerUp {
				continue // already reported once, as Docker not running
			}
			ch.Level, ch.Title = Info, fmt.Sprintf("%s could not be checked: %s", st.Name, st.Detail)
		default:
			continue
		}
		c.add(ch)
	}
}

// suggested checks projects without a usable forge.yaml, using the ports
// their own files mention.
func (c *checker) suggested(ctx context.Context) {
	if f := discover.ComposeFile(c.Root); f != "" {
		c.docker(ctx, f)
	}
	// Build a throwaway spec so ports get the same ownership rules.
	spec := devenv.Spec{Root: c.Root}
	sources := map[string]string{}
	for _, sg := range discover.Suggest(c.Root) {
		svc := devenv.Service{Name: fmt.Sprintf("port %d", sg.Port), Run: "-", Port: sg.Port}
		if sg.Owner == "docker" {
			if c.Snap.Docker == nil {
				continue
			}
			svc.Run, svc.Compose = "", sg.Name
		}
		sources[svc.Name] = sg.Source
		spec.Services = append(spec.Services, svc)
	}
	for _, st := range c.Observer.Evaluate(ctx, spec, c.Snap) {
		src := sources[st.Name]
		switch st.State {
		case devenv.Conflict:
			// The port is inferred, so this is a warning, not a failure.
			c.add(Check{ID: fmt.Sprintf("port:%d", st.Port), Level: Warn, Title: "P" + st.Detail[1:],
				Evidence: []domain.Evidence{ev("wanted by", src, "project files")}, Fix: "Stop what holds it, for example with x on the Ports tab of forge top."})
		case devenv.Running:
			c.add(Check{ID: fmt.Sprintf("port:%d", st.Port), Level: OK, Title: fmt.Sprintf("Port %d is served by this project: %s", st.Port, st.Detail),
				Evidence: []domain.Evidence{ev("wanted by", src, "project files")}})
		}
	}
}

// Repairs lists the fixes Forge can make.
func (r Report) Repairs() []actions.Repair {
	var out []actions.Repair
	for _, ch := range r.Checks {
		if ch.Repair != nil {
			out = append(out, *ch.Repair)
		}
	}
	return out
}
