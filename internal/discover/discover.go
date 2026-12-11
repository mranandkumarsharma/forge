// Package discover suggests expectations (services and ports a project
// should have running) from files in the project. It reads files only.
package discover

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// Suggestion is a service Forge thinks the project runs.
type Suggestion struct {
	Name    string `json:"name"`
	Port    int    `json:"port"`
	Owner   string `json:"owner,omitempty"` // "docker" for Compose services
	Project string `json:"project"`
	Source  string `json:"source"` // file and detail that produced it
}

const maxFile = 1 << 20 // ignore files larger than 1 MiB

func read(path string) ([]byte, bool) {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() || info.Size() > maxFile {
		return nil, false
	}
	b, err := os.ReadFile(path)
	return b, err == nil
}

// Suggest returns suggestions for one project root, one per port, sorted.
func Suggest(root string) []Suggestion {
	base := filepath.Base(root)
	var all []Suggestion
	for _, f := range []string{"compose.yaml", "compose.yml", "docker-compose.yaml", "docker-compose.yml"} {
		all = append(all, compose(root, f)...)
	}
	all = append(all, packageJSON(root, base)...)
	for _, f := range []string{".env", ".env.local", ".env.development"} {
		all = append(all, dotenv(root, f, base)...)
	}
	all = append(all, procfile(root, base)...)

	seen := map[int]bool{}
	var out []Suggestion
	for _, s := range all { // earlier sources win: Compose is the most explicit
		if s.Port < 1 || s.Port > 65535 || seen[s.Port] {
			continue
		}
		seen[s.Port] = true
		s.Project = root
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Port < out[j].Port })
	return out
}

// compose reads published ports: "8080:80", "127.0.0.1:5432:5432",
// "5432:5432/tcp", or the long form {published: 8080, target: 80}.
func compose(root, file string) []Suggestion {
	b, ok := read(filepath.Join(root, file))
	if !ok {
		return nil
	}
	var doc struct {
		Services map[string]struct {
			Ports []any `yaml:"ports"`
		} `yaml:"services"`
	}
	if yaml.Unmarshal(b, &doc) != nil {
		return nil
	}
	names := make([]string, 0, len(doc.Services))
	for n := range doc.Services {
		names = append(names, n)
	}
	sort.Strings(names)
	var out []Suggestion
	for _, name := range names {
		for _, p := range doc.Services[name].Ports {
			if port := publishedPort(p); port > 0 {
				out = append(out, Suggestion{Name: name, Port: port, Owner: "docker", Source: fmt.Sprintf("%s: service %s", file, name)})
			}
		}
	}
	return out
}

// ComposeServices lists the services in root's Compose file, sorted.
func ComposeServices(root string) []string {
	b, ok := read(filepath.Join(root, ComposeFile(root)))
	if !ok {
		return nil
	}
	var doc struct {
		Services map[string]yaml.Node `yaml:"services"`
	}
	if yaml.Unmarshal(b, &doc) != nil {
		return nil
	}
	var out []string
	for n := range doc.Services {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

func publishedPort(p any) int {
	switch v := p.(type) {
	case string:
		v = strings.SplitN(v, "/", 2)[0]
		parts := strings.Split(v, ":")
		if len(parts) < 2 {
			return 0 // container-only port: not published on the host
		}
		host := parts[len(parts)-2]
		if strings.Contains(host, "-") {
			return 0 // ranges are not single services
		}
		n, _ := strconv.Atoi(host)
		return n
	case map[string]any:
		switch pub := v["published"].(type) {
		case int:
			return pub
		case string:
			n, _ := strconv.Atoi(pub)
			return n
		}
	}
	return 0
}

var (
	portFlag = regexp.MustCompile(`(?:--port[= ]|-p[= ]?|PORT=)(\d{2,5})\b`)
	// Default ports of common dev servers, used when a script names no port.
	frameworks = []struct {
		pattern *regexp.Regexp
		port    int
	}{
		{regexp.MustCompile(`\bvite\b(?:\s+dev|\s|$)`), 5173},
		{regexp.MustCompile(`\bnext\s+dev\b`), 3000},
		{regexp.MustCompile(`\bastro\s+dev\b`), 4321},
		{regexp.MustCompile(`\breact-scripts\s+start\b`), 3000},
		{regexp.MustCompile(`\bnuxt\s+dev\b`), 3000},
		{regexp.MustCompile(`\bng\s+serve\b`), 4200},
		{regexp.MustCompile(`\bstorybook\s+dev\b`), 6006},
	}
)

func packageJSON(root, base string) []Suggestion {
	b, ok := read(filepath.Join(root, "package.json"))
	if !ok {
		return nil
	}
	var pkg struct {
		Scripts map[string]string `json:"scripts"`
	}
	if json.Unmarshal(b, &pkg) != nil {
		return nil
	}
	var out []Suggestion
	for _, script := range []string{"dev", "start", "serve", "preview", "storybook"} {
		cmd, ok := pkg.Scripts[script]
		if !ok {
			continue
		}
		name := base
		if script != "dev" && script != "start" {
			name = base + "-" + script
		}
		src := "package.json: npm run " + script
		if m := portFlag.FindStringSubmatch(cmd); m != nil {
			n, _ := strconv.Atoi(m[1])
			out = append(out, Suggestion{Name: name, Port: n, Source: src})
			continue
		}
		for _, f := range frameworks {
			if f.pattern.MatchString(cmd) {
				out = append(out, Suggestion{Name: name, Port: f.port, Source: src + " (default port)"})
				break
			}
		}
	}
	return out
}

func dotenv(root, file, base string) []Suggestion {
	b, ok := read(filepath.Join(root, file))
	if !ok {
		return nil
	}
	sc := bufio.NewScanner(strings.NewReader(string(b)))
	for sc.Scan() {
		line := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(sc.Text()), "export "))
		// Only the PORT key is read; other values (often secrets) are never kept.
		if v, ok := strings.CutPrefix(line, "PORT="); ok {
			if n, err := strconv.Atoi(strings.Trim(v, `"' `)); err == nil {
				return []Suggestion{{Name: base, Port: n, Source: file + ": PORT"}}
			}
		}
	}
	return nil
}

func procfile(root, base string) []Suggestion {
	b, ok := read(filepath.Join(root, "Procfile"))
	if !ok {
		return nil
	}
	var out []Suggestion
	sc := bufio.NewScanner(strings.NewReader(string(b)))
	for sc.Scan() {
		name, cmd, ok := strings.Cut(sc.Text(), ":")
		if !ok {
			continue
		}
		if m := portFlag.FindStringSubmatch(cmd); m != nil {
			n, _ := strconv.Atoi(m[1])
			out = append(out, Suggestion{Name: base + "-" + strings.TrimSpace(name), Port: n, Source: "Procfile: " + strings.TrimSpace(name)})
		}
	}
	return out
}
