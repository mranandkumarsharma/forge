package devenv

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/mranandkumarsharma/forge/internal/discover"
)

// Generate drafts a forge.yaml from the project's own files. The result is
// a starting point: ports are the ones those files state or imply.
func Generate(root string) ([]byte, error) {
	if real, err := filepath.EvalSymlinks(root); err == nil {
		root = real
	}
	ports := map[string]int{} // runnable or Compose service name -> port
	var b strings.Builder
	q := func(s string) string { // quoted only where YAML needs it
		out, _ := yaml.Marshal(s)
		return strings.TrimSpace(string(out))
	}
	fmt.Fprintf(&b, "# Development environment for Forge: `forge up`, `forge down`, `forge status`.\nversion: 1\nname: %s\n\nservices:\n", q(filepath.Base(root)))

	used := map[string]bool{}
	unique := func(name string) string {
		n := strings.Trim(strings.Map(func(r rune) rune {
			if serviceName.MatchString(string(r)) || strings.ContainsRune("._-", r) {
				return r
			}
			return '-'
		}, name), "._-")
		if n == "" {
			n = "service"
		}
		for base, i := n, 2; used[n]; i++ {
			n = fmt.Sprintf("%s-%d", base, i)
		}
		used[n] = true
		return n
	}
	var containers []string
	usedPorts := map[int]bool{}
	port := func(p int) {
		if p > 0 && !usedPorts[p] {
			usedPorts[p] = true
			fmt.Fprintf(&b, "    port: %d\n", p)
		}
	}
	for _, sg := range discover.Suggest(root) {
		key := sg.Source
		if sg.Owner == "docker" {
			key = "docker:" + sg.Name
		}
		if ports[key] == 0 {
			ports[key] = sg.Port
		}
	}
	for _, name := range discover.ComposeServices(root) {
		n := unique(name)
		containers = append(containers, n)
		fmt.Fprintf(&b, "  %s:\n    compose: %s\n", n, q(name))
		port(ports["docker:"+name])
	}
	count := len(containers)
	for _, rn := range discover.Runnables(root) {
		if rn.Kind != discover.KindProcess {
			continue
		}
		count++
		run := rn.Display
		if rn.Source == "Procfile" {
			run = rn.Argv[len(rn.Argv)-1] // the Procfile line, without the shell wrapper
		}
		fmt.Fprintf(&b, "  %s:\n    run: %s\n", unique(rn.Name), q(run))
		for src, p := range ports {
			if strings.HasPrefix(src, "package.json: npm run "+rn.Name) && rn.Source == "package.json" || src == "Procfile: "+rn.Name {
				port(p)
				break
			}
		}
		if len(containers) > 0 {
			fmt.Fprintf(&b, "    depends_on: [%s]\n", strings.Join(containers, ", "))
		}
	}
	if count == 0 {
		return nil, errors.New("found nothing to start: no dev, start or serve script in package.json, Compose file, or Procfile")
	}
	out := []byte(b.String())
	if _, err := Parse(root, out); err != nil {
		return nil, fmt.Errorf("the drafted file is not valid, please write it by hand: %w", err)
	}
	return out, nil
}

// Write saves data as root's forge.yaml. It never replaces an existing file.
func Write(root string, data []byte) (string, error) {
	path := filepath.Join(root, FileName)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644) // meant to be committed
	if err != nil {
		return path, err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return path, err
	}
	return path, f.Close()
}
