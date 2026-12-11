package projcheck

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"regexp"
	"sort"
	"strings"
)

// EnvFiles are the files a project's local variables are read from.
var EnvFiles = []string{".env", ".env.local", ".env.development", ".env.development.local"}

var envLine = regexp.MustCompile(`^\s*(?:export\s+)?([A-Za-z_][A-Za-z0-9_]*)\s*=(.*)$`)

// EnvNames returns the variable names defined in an env file, and whether
// each has a non-empty value. Values are never returned or kept.
func EnvNames(path string) (map[string]bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	out := map[string]bool{}
	sc := bufio.NewScanner(io.LimitReader(f, 1<<20))
	sc.Buffer(nil, 1<<20)
	quote := "" // inside a multi-line quoted value, such as a private key
	for sc.Scan() {
		line := sc.Text()
		if quote != "" {
			if strings.Contains(line, quote) {
				quote = ""
			}
			continue
		}
		m := envLine.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		v := strings.TrimSpace(m[2])
		if len(v) > 0 && (v[0] == '"' || v[0] == '\'') && !strings.Contains(v[1:], v[:1]) {
			quote = v[:1]
		}
		out[m[1]] = v != "" && v != `""` && v != "''" && !strings.HasPrefix(v, "#")
	}
	return out, sc.Err()
}

type packageJSON struct {
	Dependencies    map[string]string `json:"dependencies"`
	DevDependencies map[string]string `json:"devDependencies"`
}

// npmLock is the part of package-lock.json (versions 2 and 3) compared.
type npmLock struct {
	Packages map[string]struct {
		packageJSON
		Version  string `json:"version"`
		Optional bool   `json:"optional"`
		Dev      bool   `json:"dev"`
		DevOpt   bool   `json:"devOptional"`
		Peer     bool   `json:"peer"`
		Link     bool   `json:"link"`
	} `json:"packages"`
}

func readJSON(path string, v any) bool {
	info, err := os.Stat(path)
	if err != nil || info.Size() > 64<<20 {
		return false
	}
	b, err := os.ReadFile(path)
	return err == nil && json.Unmarshal(b, v) == nil
}

func readPackage(path string) (packageJSON, bool) {
	var p packageJSON
	ok := readJSON(path, &p)
	return p, ok
}

// lockDrift lists direct dependencies whose range in package.json differs
// from the one the lockfile was made for.
func lockDrift(pkg packageJSON, lock npmLock) []string {
	root := lock.Packages[""]
	var out []string
	diff := func(want, locked map[string]string) {
		for n, v := range want {
			if locked[n] != v {
				out = append(out, n)
			}
		}
		for n := range locked {
			if _, ok := want[n]; !ok {
				out = append(out, n)
			}
		}
	}
	diff(pkg.Dependencies, root.Dependencies)
	diff(pkg.DevDependencies, root.DevDependencies)
	sort.Strings(out)
	return out
}

// staleInstall lists packages installed at a different version than the
// lockfile's. Absent optional, development, and peer packages are normal.
func staleInstall(lock, installed npmLock) []string {
	var out []string
	for path, want := range lock.Packages {
		if path == "" || want.Link || !strings.Contains(path, "node_modules/") {
			continue
		}
		name := path[strings.LastIndex(path, "node_modules/")+len("node_modules/"):]
		got, ok := installed.Packages[path]
		switch {
		case ok && got.Version != want.Version:
			out = append(out, name+" "+got.Version+" → "+want.Version)
		case !ok && !want.Optional && !want.Dev && !want.DevOpt && !want.Peer:
			out = append(out, name+" missing")
		}
	}
	sort.Strings(out)
	return out
}
