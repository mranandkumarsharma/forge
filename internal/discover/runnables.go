package discover

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// Runnable is a way to start a project, taken from its own files. Forge
// only ever runs commands found this way, never commands sent by a client.
type Runnable struct {
	ID      string   `json:"id"`
	Project string   `json:"project"`
	Name    string   `json:"name"`    // e.g. "dev", "compose", "web"
	Kind    string   `json:"kind"`    // process | compose
	Argv    []string `json:"argv"`    // exact command
	Display string   `json:"display"` // e.g. "pnpm run dev"
	Source  string   `json:"source"`
}

// packageManager picks the tool the project's lockfile belongs to.
func packageManager(root string) string {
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
			pm := packageManager(root)
			for _, script := range []string{"dev", "start", "serve"} {
				if _, ok := pkg.Scripts[script]; ok {
					add(Runnable{Name: script, Kind: "process", Argv: []string{pm, "run", script}, Source: "package.json"})
					break // one way to start a JS project is enough
				}
			}
		}
	}
	for _, f := range []string{"compose.yaml", "compose.yml", "docker-compose.yaml", "docker-compose.yml"} {
		if _, ok := read(filepath.Join(root, f)); ok {
			add(Runnable{Name: "compose", Kind: "compose", Argv: []string{"docker", "compose", "-f", f, "up", "-d"}, Source: f})
			break
		}
	}
	if b, ok := read(filepath.Join(root, "Procfile")); ok {
		sc := bufio.NewScanner(strings.NewReader(string(b)))
		for sc.Scan() {
			name, cmd, ok := strings.Cut(sc.Text(), ":")
			name, cmd = strings.TrimSpace(name), strings.TrimSpace(cmd)
			if !ok || name == "" || cmd == "" || strings.HasPrefix(name, "#") {
				continue
			}
			// Procfile commands are shell lines; run them the way Foreman does.
			add(Runnable{Name: name, Kind: "process", Argv: []string{"/bin/sh", "-c", cmd}, Source: "Procfile"})
		}
	}
	return out
}
