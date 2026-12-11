// Package devenv describes a project's development environment: the
// forge.yaml file, the order its services start in, and how the services
// compare with what is actually running. It changes nothing; starting and
// stopping happen in internal/actions.
package devenv

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"

	"gopkg.in/yaml.v3"

	"github.com/mranandkumarsharma/forge/internal/collectors/httpcheck"
	"github.com/mranandkumarsharma/forge/internal/discover"
	"github.com/mranandkumarsharma/forge/internal/toolchain"
)

// FileName is the environment file, at the project root.
const FileName = "forge.yaml"

// DefaultReadyTimeout is how long a service may take to become ready.
const DefaultReadyTimeout = 60 * time.Second

// DefaultTaskTimeout is how long a `once` command may run.
const DefaultTaskTimeout = 5 * time.Minute

// ErrNoFile means the project has no forge.yaml.
var ErrNoFile = errors.New("no " + FileName)

// Spec is a validated forge.yaml.
type Spec struct {
	Root     string // symlink-resolved project root
	Name     string
	Requires Requires
	Services []Service // in start order: dependencies first
}

// Requires lists what must exist before anything starts.
type Requires struct {
	Tools map[string]string `yaml:"tools"` // runtime -> version constraint
	Env   []string          `yaml:"env"`   // variable names that must be set
}

// Service is one thing the project runs.
type Service struct {
	Name string `yaml:"-"`
	// Exactly one of Run and Compose is set.
	Run     string `yaml:"run"`     // shell command
	Compose string `yaml:"compose"` // service name in the Compose file

	Dir string `yaml:"dir"` // relative to the project root
	// Once marks a command that finishes, such as a migration.
	Once         bool          `yaml:"once"`
	Port         int           `yaml:"port"`
	URL          string        `yaml:"url"` // healthy when it answers 2xx or 3xx
	DependsOn    []string      `yaml:"depends_on"`
	ReadyTimeout time.Duration `yaml:"ready_timeout"`
}

var serviceName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// Load reads root's forge.yaml. The error wraps ErrNoFile when there is none.
func Load(root string) (Spec, error) {
	if real, err := filepath.EvalSymlinks(root); err == nil {
		root = real
	}
	path := filepath.Join(root, FileName)
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return Spec{}, fmt.Errorf("%w in %s", ErrNoFile, root)
	}
	if err != nil {
		return Spec{}, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 1<<20))
	if err != nil {
		return Spec{}, err
	}
	s, err := Parse(root, b)
	if err != nil {
		return Spec{}, fmt.Errorf("%s: %w", path, err)
	}
	return s, nil
}

// Parse validates the contents of a forge.yaml for the project at root.
// Unknown keys are errors: a typo must not silently change what starts.
func Parse(root string, data []byte) (Spec, error) {
	var doc struct {
		Version  int                `yaml:"version"`
		Name     string             `yaml:"name"`
		Requires Requires           `yaml:"requires"`
		Services map[string]Service `yaml:"services"`
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&doc); err != nil && !errors.Is(err, io.EOF) {
		return Spec{}, err
	}
	if doc.Version > 1 {
		return Spec{}, fmt.Errorf("version %d is newer than this Forge understands (1)", doc.Version)
	}
	s := Spec{Root: root, Name: doc.Name, Requires: doc.Requires}
	if s.Name == "" {
		s.Name = filepath.Base(root)
	}

	var errs []error
	bad := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }
	if !printable(s.Name) {
		bad("name contains hidden or control characters")
	}
	for tool, c := range s.Requires.Tools {
		if !toolchain.Known(tool) {
			bad("requires.tools: unknown tool %q (known: %s)", tool, strings.Join(toolchain.Names(), ", "))
		} else if _, known := toolchain.Satisfies("1.0.0", c); !known {
			bad("requires.tools.%s: cannot understand version %q", tool, c)
		}
	}
	for _, name := range s.Requires.Env {
		if !envName.MatchString(name) {
			bad("requires.env: %q is not a variable name (list names only, never values)", name)
		}
	}
	if len(doc.Services) == 0 {
		bad("services: at least one is required")
	}
	ports := map[int]string{}
	names := fileOrder(data)
	for _, name := range names {
		svc := doc.Services[name]
		svc.Name, svc.Run = name, strings.TrimSpace(svc.Run)
		at := "services." + name
		if !serviceName.MatchString(name) {
			bad("%s: names use letters, digits, '.', '_' and '-'", at)
		}
		switch {
		case (svc.Run == "") == (svc.Compose == ""):
			bad("%s: set exactly one of run and compose", at)
		// What the user confirms must be what runs: refuse characters that
		// could hide or reorder part of the command on screen.
		case !printable(svc.Run):
			bad("%s.run: contains a line break or hidden characters; put longer commands in a script", at)
		case svc.Compose != "" && !serviceName.MatchString(svc.Compose):
			bad("%s.compose: %q is not a Compose service name", at, svc.Compose)
		}
		if svc.Once && (svc.Compose != "" || svc.Port != 0 || svc.URL != "") {
			bad("%s: once is for commands that finish; it cannot have compose, port, or url", at)
		}
		if svc.Dir != "" && (!filepath.IsLocal(svc.Dir) || !printable(svc.Dir)) {
			bad("%s.dir: must be a path inside the project", at)
		}
		if svc.Port < 0 || svc.Port > 65535 {
			bad("%s.port: %d is not a port", at, svc.Port)
		}
		if svc.Port > 0 {
			if other, dup := ports[svc.Port]; dup {
				bad("%s.port: %d is also used by %s", at, svc.Port, other)
			}
			ports[svc.Port] = name
		}
		if svc.URL != "" {
			if err := httpcheck.Local(svc.URL); err != nil || !printable(svc.URL) {
				bad("%s.url: must be an http or https URL on this Mac", at)
			}
		}
		if svc.ReadyTimeout < 0 || svc.ReadyTimeout > time.Hour {
			bad("%s.ready_timeout: must be between 0 and 1h", at)
		}
		for _, d := range svc.DependsOn {
			if _, ok := doc.Services[d]; !ok {
				bad("%s.depends_on: no service named %q", at, d)
			}
		}
		doc.Services[name] = svc
	}
	if len(errs) > 0 {
		return Spec{}, errors.Join(errs...)
	}
	var err error
	s.Services, err = order(names, doc.Services)
	return s, err
}

var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// printable rejects control characters and invisible formatting characters
// such as bidirectional overrides.
func printable(s string) bool {
	for _, r := range s {
		if !unicode.IsPrint(r) || r == unicode.ReplacementChar {
			return false
		}
	}
	return true
}

// fileOrder returns the service names as written, so services start in the
// order the author listed them wherever dependencies allow.
func fileOrder(data []byte) []string {
	var doc struct {
		Services yaml.Node `yaml:"services"`
	}
	_ = yaml.Unmarshal(data, &doc) // already decoded successfully by Parse
	var out []string
	for i := 0; i+1 < len(doc.Services.Content); i += 2 {
		out = append(out, doc.Services.Content[i].Value)
	}
	return out
}

// order sorts services so dependencies come first.
func order(names []string, m map[string]Service) ([]Service, error) {
	const visiting, done = 1, 2
	state := map[string]int{}
	var out []Service
	var visit func(n string, path []string) error
	visit = func(n string, path []string) error {
		switch state[n] {
		case done:
			return nil
		case visiting:
			return fmt.Errorf("services depend on each other in a circle: %s", strings.Join(append(path, n), " -> "))
		}
		state[n] = visiting
		for _, d := range m[n].DependsOn {
			if err := visit(d, append(path, n)); err != nil {
				return err
			}
		}
		state[n] = done
		out = append(out, m[n])
		return nil
	}
	for _, n := range names {
		if err := visit(n, nil); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// Select returns the named services in start order, with everything they
// depend on when deps is set. No names selects all services.
func (s Spec) Select(names []string, deps bool) ([]Service, error) {
	if len(names) == 0 {
		return s.Services, nil
	}
	byName := map[string]Service{}
	for _, svc := range s.Services {
		byName[svc.Name] = svc
	}
	want := map[string]bool{}
	var add func(n string)
	add = func(n string) {
		if want[n] {
			return
		}
		want[n] = true
		if deps {
			for _, d := range byName[n].DependsOn {
				add(d)
			}
		}
	}
	for _, n := range names {
		if _, ok := byName[n]; !ok {
			var all []string
			for _, svc := range s.Services {
				all = append(all, svc.Name)
			}
			sort.Strings(all)
			return nil, fmt.Errorf("no service named %q in %s (services: %s)", n, FileName, strings.Join(all, ", "))
		}
		add(n)
	}
	var out []Service
	for _, svc := range s.Services {
		if want[svc.Name] {
			out = append(out, svc)
		}
	}
	return out, nil
}

// WorkDir is the directory a service runs in.
func (s Spec) WorkDir(svc Service) string { return filepath.Join(s.Root, svc.Dir) }

// Dirs lists the project root and every distinct service directory.
func (s Spec) Dirs() []string {
	out, seen := []string{s.Root}, map[string]bool{s.Root: true}
	for _, svc := range s.Services {
		if d := s.WorkDir(svc); !seen[d] {
			seen[d] = true
			out = append(out, d)
		}
	}
	return out
}

// Timeout is how long the service may take to become ready or finish.
func (svc Service) Timeout() time.Duration {
	switch {
	case svc.ReadyTimeout > 0:
		return svc.ReadyTimeout
	case svc.Once:
		return DefaultTaskTimeout
	case svc.Compose != "":
		return DefaultTaskTimeout // may need to pull an image
	}
	return DefaultReadyTimeout
}

// Runnable returns the command that starts svc. compose is the Compose
// command to use, for example ["docker", "compose"]; nil uses that default.
func (s Spec) Runnable(svc Service, compose []string) discover.Runnable {
	// The ID names the service, not its command, so that a process started
	// before forge.yaml was edited is still recognized.
	sum := sha256.Sum256([]byte(s.Root + "\x00" + FileName + "\x00" + svc.Name))
	rn := discover.Runnable{ID: hex.EncodeToString(sum[:6]), Project: s.Root, Name: svc.Name, Dir: s.WorkDir(svc),
		Source: FileName, Timeout: svc.Timeout(), Kind: discover.KindProcess, Argv: []string{"/bin/sh", "-c", svc.Run}, Display: svc.Run}
	if svc.Port > 0 || svc.URL != "" {
		rn.Settle = 200 * time.Millisecond // readiness is checked separately
	}
	switch {
	case svc.Compose != "":
		if len(compose) == 0 {
			compose = []string{"docker", "compose"}
		}
		rn.Kind = discover.KindCompose
		rn.Argv = append([]string{}, compose...)
		if f := discover.ComposeFile(rn.Dir); f != "" {
			rn.Argv = append(rn.Argv, "-f", f)
		}
		// --wait returns once the container is running and, if it defines a
		// health check, healthy.
		rn.Argv = append(rn.Argv, "up", "-d", "--wait", svc.Compose)
		rn.Display = strings.Join(rn.Argv, " ")
	case svc.Once:
		rn.Kind = discover.KindTask
	}
	return rn
}
