package discover

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
)

// Runnable is a way to start a project, taken from its own files. Forge
// only ever runs commands found this way, never commands sent by a client.
type Runnable struct {
	ID      string   `json:"id"`
	Project string   `json:"project"`
	Name    string   `json:"name"`    // e.g. "dev", "compose", "web"
	Kind    string   `json:"kind"`    // process | compose | task
	Argv    []string `json:"argv"`    // exact command
	Display string   `json:"display"` // e.g. "pnpm run dev"
	Source  string   `json:"source"`

	Dir     string        `json:"dir,omitempty"` // working directory; empty means Project
	Timeout time.Duration `json:"-"`             // limit for compose and task commands
	Settle  time.Duration `json:"-"`             // how long it must survive to count as started; 0 uses the runner's
}

// Kinds of Runnable. A process keeps running; the others run to completion.
const (
	KindProcess = "process"
	KindCompose = "compose"
	KindTask    = "task"
)

// Printable reports whether s looks on screen like what it is: no control
// characters and no invisible formatting such as bidirectional overrides.
func Printable(s string) bool {
	for _, r := range s {
		if !unicode.IsPrint(r) || r == unicode.ReplacementChar {
			return false
		}
	}
	return true
}

// ComposeFile returns the name of dir's Compose file, or "".
func ComposeFile(dir string) string {
	for _, f := range []string{"compose.yaml", "compose.yml", "docker-compose.yaml", "docker-compose.yml"} {
		if _, ok := read(filepath.Join(dir, f)); ok {
			return f
		}
	}
	return ""
}

// PackageManager picks the tool the project's lockfile belongs to.
func PackageManager(root string) string {
	for _, c := range []struct{ file, tool string }{
		{"pnpm-lock.yaml", "pnpm"}, {"yarn.lock", "yarn"}, {"bun.lockb", "bun"}, {"bun.lock", "bun"},
	} {
		if _, err := os.Stat(filepath.Join(root, c.file)); err == nil {
			return c.tool
		}
	}
	return "npm"
}

// Runnables lists start commands for a project.
func Runnables(root string) []Runnable {
	var out []Runnable
	add := func(r Runnable) {
		r.Project = root
		sum := sha256.Sum256([]byte(root + "\x00" + strings.Join(r.Argv, "\x00")))
		r.ID = hex.EncodeToString(sum[:6])
		r.Display = strings.Join(r.Argv, " ")
		out = append(out, r)
	}
	if b, ok := read(filepath.Join(root, "package.json")); ok {
		var pkg struct {
			Scripts map[string]string `json:"scripts"`
		}
		if json.Unmarshal(b, &pkg) == nil {
			pm := PackageManager(root)
			for _, script := range []string{"dev", "start", "serve"} {
				if _, ok := pkg.Scripts[script]; ok {
					add(Runnable{Name: script, Kind: "process", Argv: []string{pm, "run", script}, Source: "package.json"})
					break // one way to start a JS project is enough
				}
			}
		}
	}
	if f := ComposeFile(root); f != "" {
		add(Runnable{Name: "compose", Kind: KindCompose, Argv: []string{"docker", "compose", "-f", f, "up", "-d"}, Source: f})
	}
	if b, ok := read(filepath.Join(root, "Procfile")); ok {
		sc := bufio.NewScanner(strings.NewReader(string(b)))
		for sc.Scan() {
			name, cmd, ok := strings.Cut(sc.Text(), ":")
			name, cmd = strings.TrimSpace(name), strings.TrimSpace(cmd)
			if !ok || name == "" || cmd == "" || strings.HasPrefix(name, "#") {
				continue
			}
			// The user confirms this text, so it must look like what runs.
			if !Printable(name) || !Printable(cmd) {
				continue
			}
			// Procfile commands are shell lines; run them the way Foreman does.
			add(Runnable{Name: name, Kind: "process", Argv: []string{"/bin/sh", "-c", cmd}, Source: "Procfile"})
		}
	}
	return out
}
