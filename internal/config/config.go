// Package config loads and validates ~/.config/forge/config.yaml.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/mranandkumarsharma/forge/internal/platform"
)

// CurrentVersion is the config schema version this build understands.
const CurrentVersion = 1

type Config struct {
	Version       int            `yaml:"version"`
	Projects      Projects       `yaml:"projects"`
	MonitoredDirs []MonitoredDir `yaml:"monitored_dirs"`
	Expectations  []Expectation  `yaml:"expectations"`
	Retention     Retention      `yaml:"retention"`
	// Editor and Terminal name the apps the dashboard opens projects in,
	// e.g. "Cursor" or "iTerm". Empty picks the first installed one.
	Editor   string `yaml:"editor,omitempty"`
	Terminal string `yaml:"terminal,omitempty"`
}

type Projects struct {
	Roots    []string `yaml:"roots"`
	MaxDepth int      `yaml:"max_depth"`
	Exclude  []string `yaml:"exclude"`
}

type MonitoredDir struct {
	Path            string   `yaml:"path"`
	GrowthThreshold ByteSize `yaml:"growth_threshold"`
}

// Expectation declares a service the user expects to be running.
type Expectation struct {
	Name    string `yaml:"name" json:"name"`
	Port    int    `yaml:"port" json:"port"`
	Owner   string `yaml:"owner,omitempty" json:"owner,omitempty"`     // process name, or "docker"
	Project string `yaml:"project,omitempty" json:"project,omitempty"` // project root path
	// URL, when set, is requested every check; a 4xx/5xx response, error,
	// or timeout is a finding. It must point to this Mac.
	URL string `yaml:"url,omitempty" json:"url,omitempty"`
}

type Retention struct {
	Days      int      `yaml:"days"`
	MaxDBSize ByteSize `yaml:"max_db_size"`
}

// Default returns the configuration used when no file exists.
// Roots are a few common locations; the home directory itself is never a
// default root.
func Default() Config {
	return Config{
		Version: CurrentVersion,
		Projects: Projects{
			Roots:    []string{"~/code", "~/src", "~/dev", "~/Projects", "~/Documents"},
			MaxDepth: 4,
			Exclude:  []string{"node_modules", ".git", ".venv", "venv", "vendor", "dist", "build", "target", ".next", "__pycache__"},
		},
		Retention: Retention{Days: 14, MaxDBSize: 200 << 20},
	}
}

// Warning is a non-fatal configuration problem.
type Warning struct {
	Message string `json:"message"`
}

// Loaded is the result of Load.
type Loaded struct {
	Config   Config
	Path     string
	Exists   bool // false: defaults are in use
	Warnings []Warning
}

// Load reads path. A missing file yields defaults. Unknown keys are warnings;
// invalid values are errors.
func Load(path string) (Loaded, error) {
	out := Loaded{Config: Default(), Path: path}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return out, out.Config.normalize()
	}
	if err != nil {
		return out, fmt.Errorf("reading config: %w", err)
	}
	out.Exists = true

	if info, err := os.Stat(path); err == nil && info.Mode().Perm()&0o077 != 0 {
		out.Warnings = append(out.Warnings, Warning{fmt.Sprintf("config file is readable by other users (mode %o); run: chmod 600 %s", info.Mode().Perm(), path)})
	}

	cfg := Default()
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&cfg); err != nil && !errors.Is(err, io.EOF) { // empty file: defaults
		var te *yaml.TypeError
		if !errors.As(err, &te) || !onlyUnknownFields(te) {
			return out, fmt.Errorf("parsing %s: %w", path, err)
		}
		for _, e := range te.Errors {
			out.Warnings = append(out.Warnings, Warning{"ignored " + e})
		}
		// Re-decode leniently so known fields still apply.
		cfg = Default()
		if err := yaml.Unmarshal(data, &cfg); err != nil {
			return out, fmt.Errorf("parsing %s: %w", path, err)
		}
	}
	if cfg.Version > CurrentVersion {
		return out, fmt.Errorf("config version %d is newer than this Forge understands (%d)", cfg.Version, CurrentVersion)
	}
	if err := cfg.normalize(); err != nil {
		return out, fmt.Errorf("%s: %w", path, err)
	}
	out.Config = cfg
	out.Warnings = append(out.Warnings, cfg.advisories()...)
	return out, nil
}

func onlyUnknownFields(te *yaml.TypeError) bool {
	for _, e := range te.Errors {
		if !strings.Contains(e, "not found in type") {
			return false
		}
	}
	return true
}

// normalize expands paths and validates values.
func (c *Config) normalize() error {
	var errs []error
	if c.Version == 0 {
		c.Version = CurrentVersion
	}
	if c.Projects.MaxDepth < 1 || c.Projects.MaxDepth > 10 {
		errs = append(errs, fmt.Errorf("projects.max_depth must be between 1 and 10, got %d", c.Projects.MaxDepth))
	}
	for i, r := range c.Projects.Roots {
		p, err := expand(r)
		if err != nil {
			errs = append(errs, fmt.Errorf("projects.roots[%d]: %w", i, err))
		}
		c.Projects.Roots[i] = p
	}
	for i := range c.MonitoredDirs {
		d := &c.MonitoredDirs[i]
		p, err := expand(d.Path)
		if err != nil {
			errs = append(errs, fmt.Errorf("monitored_dirs[%d].path: %w", i, err))
		}
		d.Path = p
		if d.GrowthThreshold <= 0 {
			errs = append(errs, fmt.Errorf("monitored_dirs[%d].growth_threshold must be positive", i))
		}
	}
	seen := map[string]bool{}
	for i := range c.Expectations {
		e := &c.Expectations[i]
		if e.Name == "" {
			errs = append(errs, fmt.Errorf("expectations[%d].name is required", i))
		} else if seen[e.Name] {
			errs = append(errs, fmt.Errorf("expectations[%d].name %q is duplicated", i, e.Name))
		}
		seen[e.Name] = true
		if e.Port < 1 || e.Port > 65535 {
			errs = append(errs, fmt.Errorf("expectations[%d].port must be 1-65535, got %d", i, e.Port))
		}
		if e.URL != "" {
			if err := localURL(e.URL); err != nil {
				errs = append(errs, fmt.Errorf("expectations[%d].url: %w", i, err))
			}
		}
		if e.Project != "" {
			p, err := expand(e.Project)
			if err != nil {
				errs = append(errs, fmt.Errorf("expectations[%d].project: %w", i, err))
			}
			e.Project = p
		}
	}
	if c.Retention.Days < 1 {
		errs = append(errs, fmt.Errorf("retention.days must be at least 1, got %d", c.Retention.Days))
	}
	if c.Retention.MaxDBSize < 1<<20 {
		errs = append(errs, fmt.Errorf("retention.max_db_size must be at least 1MiB"))
	}
	return errors.Join(errs...)
}

// localURL accepts http(s) URLs on this Mac only.
func localURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return err
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return errors.New("must be http or https")
	}
	switch u.Hostname() {
	case "localhost", "127.0.0.1", "::1":
		return nil
	}
	return errors.New("must point to this Mac (localhost, 127.0.0.1, or ::1)")
}

func expand(p string) (string, error) {
	if strings.TrimSpace(p) == "" {
		return "", errors.New("path is empty")
	}
	p, err := platform.ExpandHome(p)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(p) {
		return "", fmt.Errorf("path %q must be absolute or start with ~/", p)
	}
	return filepath.Clean(p), nil
}

// advisories are valid-but-questionable settings.
func (c *Config) advisories() []Warning {
	var w []Warning
	home, _ := os.UserHomeDir()
	for _, r := range c.Projects.Roots {
		if r == home || r == "/" {
			w = append(w, Warning{fmt.Sprintf("project root %s scans broadly; prefer specific directories", platform.RedactHome(r))})
		}
	}
	return w
}

// WriteDefault creates the config file with defaults and comments, mode 0600.
// It refuses to overwrite an existing file.
func WriteDefault(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(defaultFile); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

const defaultFile = `# Forge configuration. All fields are optional.
version: 1

projects:
  # Directories searched for projects. Forge never scans your whole home
  # directory by default. Missing directories are skipped.
  roots: [~/code, ~/src, ~/dev, ~/Projects, ~/Documents]
  max_depth: 4
  exclude: [node_modules, .git, .venv, venv, vendor, dist, build, target, .next, __pycache__]

# Directories whose growth Forge reports between snapshots.
monitored_dirs: []
#  - path: ~/Library/Caches/go-build
#    growth_threshold: 2GiB

# Services you expect to be running. Without entries here, Forge does not
# guess which services should exist.
expectations: []
#  - name: postgres
#    port: 5432
#    owner: postgres        # process name, or "docker"
#  - name: web-dev
#    port: 3000
#    project: ~/code/webapp

retention:
  days: 14
  max_db_size: 200MiB
`
