package toolchain

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/mranandkumarsharma/forge/internal/runner"
)

// Requirement is a runtime version a project file asks for.
type Requirement struct {
	Tool       string `json:"tool"` // node | python | go | ruby | java
	Constraint string `json:"constraint"`
	Source     string `json:"source"` // file that states it
	// Pin is true for version-manager files, which name one version rather
	// than a supported range: a small difference is then only a warning.
	Pin bool `json:"pin"`
}

// Installed is the runtime a command started by Forge would use.
type Installed struct {
	Version string `json:"version"`
	Path    string `json:"path"`
}

// Tools are the runtimes Forge can check, with their version commands.
var tools = map[string][]string{
	"node":   {"node", "--version"},
	"python": {"python3", "--version"},
	"go":     {"go", "version"},
	"ruby":   {"ruby", "--version"},
	"java":   {"java", "-version"},
}

// Known reports whether Forge can check tool.
func Known(tool string) bool { _, ok := tools[tool]; return ok }

// Names lists the runtimes Forge can check.
func Names() []string {
	var out []string
	for t := range tools {
		out = append(out, t)
	}
	sort.Strings(out)
	return out
}

func firstLine(path string) string {
	b, err := os.ReadFile(path)
	if err != nil || len(b) > 64<<10 {
		return ""
	}
	for _, l := range strings.Split(string(b), "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "#") {
			return l
		}
	}
	return ""
}

var (
	goDirective    = regexp.MustCompile(`(?m)^go\s+(\d\S*)`)
	requiresPython = regexp.MustCompile(`(?m)^\s*requires-python\s*=\s*["']([^"']+)["']`)
)

// Requirements reads the runtime versions dir's files ask for.
func Requirements(dir string) []Requirement {
	var out []Requirement
	add := func(tool, constraint, source string, pin bool) {
		if constraint = strings.TrimSpace(constraint); constraint != "" {
			out = append(out, Requirement{Tool: tool, Constraint: constraint, Source: source, Pin: pin})
		}
	}
	for _, f := range []struct{ file, tool string }{
		{".nvmrc", "node"}, {".node-version", "node"}, {".python-version", "python"}, {".ruby-version", "ruby"}, {".java-version", "java"},
	} {
		add(f.tool, strings.TrimPrefix(firstLine(filepath.Join(dir, f.file)), "ruby-"), f.file, true)
	}
	if b, err := os.ReadFile(filepath.Join(dir, ".tool-versions")); err == nil {
		names := map[string]string{"nodejs": "node", "node": "node", "python": "python", "golang": "go", "go": "go", "ruby": "ruby", "java": "java"}
		sc := bufio.NewScanner(strings.NewReader(string(b)))
		for sc.Scan() {
			f := strings.Fields(sc.Text())
			if len(f) >= 2 && names[f[0]] != "" {
				add(names[f[0]], f[1], ".tool-versions", true)
			}
		}
	}
	if b, err := os.ReadFile(filepath.Join(dir, "package.json")); err == nil {
		var pkg struct {
			Engines map[string]any `json:"engines"`
		}
		if json.Unmarshal(b, &pkg) == nil {
			if v, ok := pkg.Engines["node"].(string); ok {
				add("node", v, "package.json engines", false)
			}
		}
	}
	if b, err := os.ReadFile(filepath.Join(dir, "go.mod")); err == nil {
		if m := goDirective.FindSubmatch(b); m != nil {
			add("go", ">="+string(m[1]), "go.mod", false)
		}
	}
	if b, err := os.ReadFile(filepath.Join(dir, "pyproject.toml")); err == nil {
		if m := requiresPython.FindSubmatch(b); m != nil {
			add("python", string(m[1]), "pyproject.toml", false)
		}
	}
	return out
}

// usedBy maps files that show a project uses a runtime without stating a
// version.
var usedBy = map[string][]string{
	"node":   {"package.json"},
	"python": {"pyproject.toml", "requirements.txt", "Pipfile", "setup.py"},
	"go":     {"go.mod"},
	"ruby":   {"Gemfile"},
	"java":   {"pom.xml", "build.gradle", "build.gradle.kts"},
}

// Uses lists the runtimes dir's files show it needs.
func Uses(dir string) []string {
	seen := map[string]bool{}
	for _, r := range Requirements(dir) {
		seen[r.Tool] = true
	}
	for tool, files := range usedBy {
		for _, f := range files {
			if _, err := os.Stat(filepath.Join(dir, f)); err == nil {
				seen[tool] = true
			}
		}
	}
	var out []string
	for t := range seen {
		out = append(out, t)
	}
	sort.Strings(out)
	return out
}

var versionNumber = regexp.MustCompile(`\d+\.\d+(?:\.\d+)?`)

// Find returns the version of tool that a command run in dir would use. A
// Python virtual environment in dir is identified from its pyvenv.cfg; its
// interpreter is a file inside the project, so it is not executed.
func Find(ctx context.Context, tool, dir string) (Installed, error) {
	argv, ok := tools[tool]
	if !ok {
		return Installed{}, fmt.Errorf("unknown tool %q", tool)
	}
	if tool == "python" {
		for _, venv := range []string{".venv", "venv"} {
			if v := venvVersion(filepath.Join(dir, venv, "pyvenv.cfg")); v != "" {
				return Installed{Version: v, Path: filepath.Join(dir, venv)}, nil
			}
		}
	}
	bin, err := runner.LookPath(argv[0])
	if err != nil {
		return Installed{}, err
	}
	if !filepath.IsAbs(bin) { // a relative PATH entry could name a file in the project
		return Installed{}, fmt.Errorf("%s not found in PATH", argv[0])
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, argv[1:]...)
	// Version managers pick a version from the directory. GOTOOLCHAIN stops
	// `go version` from downloading the toolchain go.mod names.
	cmd.Dir, cmd.Env = dir, append(runner.Environ(), "GOTOOLCHAIN=local")
	out, err := cmd.CombinedOutput() // java prints its version to stderr
	if err != nil {
		return Installed{}, fmt.Errorf("%s does not run: %w", bin, err)
	}
	v := versionNumber.FindString(string(out))
	if v == "" {
		return Installed{}, fmt.Errorf("%s printed no version", bin)
	}
	return Installed{Version: v, Path: bin}, nil
}

func venvVersion(cfg string) string {
	b, err := os.ReadFile(cfg)
	if err != nil {
		return ""
	}
	for _, l := range strings.Split(string(b), "\n") {
		k, v, ok := strings.Cut(l, "=")
		if k = strings.TrimSpace(k); ok && (k == "version" || k == "version_info") {
			return versionNumber.FindString(v)
		}
	}
	return ""
}
