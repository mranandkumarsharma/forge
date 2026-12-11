package projcheck

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mranandkumarsharma/forge/internal/domain"
	"github.com/mranandkumarsharma/forge/internal/store"
	"github.com/mranandkumarsharma/forge/internal/toolchain"
)

func project(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		p := filepath.Join(dir, name)
		os.MkdirAll(filepath.Dir(p), 0o700)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func check(dir string, versions map[string]string, snap store.Snapshot) (Report, map[string]Check) {
	rep := Run(context.Background(), Input{Root: dir, Snap: snap,
		Compose: func(context.Context) ([]string, error) { return []string{"docker", "compose"}, nil },
		Find: func(_ context.Context, tool, _ string) (toolchain.Installed, error) {
			if v := versions[tool]; v != "" {
				return toolchain.Installed{Version: v, Path: "/bin/" + tool}, nil
			}
			return toolchain.Installed{}, errors.New("not found in PATH")
		}})
	m := map[string]Check{}
	for _, c := range rep.Checks {
		m[c.ID] = c
	}
	return rep, m
}

func TestToolVersions(t *testing.T) {
	for _, c := range []struct {
		files map[string]string
		id    string
		have  string
		want  Level
	}{
		{map[string]string{".nvmrc": "20.11.0"}, "tool.node", "20.11.0", OK},
		{map[string]string{".nvmrc": "20.11.0"}, "tool.node", "20.15.1", Warn},
		{map[string]string{".nvmrc": "20.11.0"}, "tool.node", "22.1.0", Fail},
		{map[string]string{".nvmrc": "lts/*"}, "tool.node", "22.1.0", Info},
		{map[string]string{".nvmrc": "20"}, "tool.node", "", Fail},
		{map[string]string{".python-version": "3.11.2"}, "tool.python", "3.12.0", Fail},
		{map[string]string{"go.mod": "module x\ngo 1.30\n"}, "tool.go", "1.27.5", Warn},
		{map[string]string{"package.json": `{"engines":{"node":">=18"}}`}, "tool.node", "16.0.0", Fail},
	} {
		tool := strings.TrimPrefix(c.id, "tool.")
		_, m := check(project(t, c.files), map[string]string{tool: c.have}, store.Snapshot{})
		got := m[c.id]
		if got.Level != c.want {
			t.Errorf("%v with %s %q: %s (%s), want %s", c.files, tool, c.have, got.Level, got.Title, c.want)
		}
		if (got.Level == Fail || got.Level == Warn) && (got.Fix == "" || len(got.Evidence) == 0) {
			t.Errorf("problem without a fix or evidence: %+v", got)
		}
	}
}

const pkg = `{"dependencies":{"a":"^1"}}`

func lock(version string) string {
	return `{"packages":{"":{"dependencies":{"a":"^1"}},"node_modules/a":{"version":"` + version + `"},"node_modules/opt":{"version":"1.0.0","optional":true}}}`
}

func TestNodePackages(t *testing.T) {
	node := map[string]string{"node": "20.0.0"}
	_, m := check(project(t, map[string]string{"package.json": pkg, "package-lock.json": lock("1.0.0")}), node, store.Snapshot{})
	if c := m["dependencies"]; c.Level != Fail || c.Repair == nil || strings.Join(c.Repair.Argv, " ") != "npm ci" {
		t.Errorf("not installed: %+v", c)
	}
	_, m = check(project(t, map[string]string{"package.json": pkg, "package-lock.json": lock("1.0.0"), "node_modules/.package-lock.json": `{"packages":{"node_modules/a":{"version":"1.0.0"}}}`}), node, store.Snapshot{})
	if c := m["dependencies"]; c.Level != OK { // the absent optional package is normal
		t.Errorf("up to date: %+v", c)
	}
	_, m = check(project(t, map[string]string{"package.json": pkg, "package-lock.json": lock("1.2.0"), "node_modules/.package-lock.json": `{"packages":{"node_modules/a":{"version":"1.0.0"}}}`}), node, store.Snapshot{})
	if c := m["dependencies"]; c.Level != Warn || !strings.Contains(c.Evidence[0].Value, "a 1.0.0 → 1.2.0") {
		t.Errorf("stale: %+v", c)
	}
	_, m = check(project(t, map[string]string{"package.json": `{"dependencies":{"a":"^2"}}`, "package-lock.json": lock("1.0.0")}), node, store.Snapshot{})
	if c := m["lockfile"]; c.Level != Warn {
		t.Errorf("lockfile drift: %+v", c)
	}
	if c := m["dependencies"]; strings.Join(c.Repair.Argv, " ") != "npm install" { // npm ci would refuse
		t.Errorf("repair = %+v", c.Repair)
	}
}

func TestEnvFilesNeverExposeValues(t *testing.T) {
	dir := project(t, map[string]string{
		".env.example": "A=\nB=\nexport C=x\n",
		".env":         "A=topsecret\nKEY=\"-----BEGIN\nFAKE=topsecret\n-----END\"\nEMPTY=\n",
		"forge.yaml":   "requires: {env: [A, EMPTY]}\nservices: {x: {run: x}}\n",
	})
	rep, m := check(dir, nil, store.Snapshot{})
	if c := m["env"]; c.Level != Warn || c.Evidence[0].Value != "B, C" {
		t.Errorf("env = %+v", c)
	}
	if c := m["env.required"]; c.Level != Fail || !strings.Contains(c.Title, "EMPTY") || strings.Contains(c.Title, "A,") {
		t.Errorf("required = %+v", c)
	}
	b, _ := json.Marshal(rep)
	if strings.Contains(string(b), "topsecret") {
		t.Error("report contains a value")
	}
	names, _ := EnvNames(filepath.Join(dir, ".env"))
	if _, leaked := names["FAKE"]; leaked || !names["KEY"] {
		t.Errorf("multi-line value misread: %v", names)
	}
}

func TestMissingEnvOffersCopy(t *testing.T) {
	_, m := check(project(t, map[string]string{".env.example": "A=\n"}), nil, store.Snapshot{})
	if c := m["env"]; c.Level != Fail || c.Repair == nil || c.Repair.To != ".env" {
		t.Errorf("env = %+v", c)
	}
}

func TestDockerAndPorts(t *testing.T) {
	dir := project(t, map[string]string{"compose.yaml": "services: {db: {image: x, ports: ['5432:5432']}}", "package.json": `{"scripts":{"dev":"vite --port 4000"}}`})
	pid, cwd := 10, "/elsewhere"
	snap := store.Snapshot{Processes: []domain.Process{{ProcessKey: domain.ProcessKey{PID: pid}, Name: "ruby", Cwd: &cwd}},
		Listeners: []domain.Listener{{Protocol: domain.TCP, Port: 4000, PID: &pid}}}
	_, m := check(dir, map[string]string{"node": "20.0.0"}, snap)
	if c := m["docker.engine"]; c.Level != Fail {
		t.Errorf("engine = %+v", c)
	}
	if c := m["port:4000"]; c.Level != Warn || !strings.Contains(c.Title, "Port 4000 is held by ruby (PID 10)") {
		t.Errorf("port = %+v", c)
	}
}

func TestInvalidFileIsReported(t *testing.T) {
	rep, m := check(project(t, map[string]string{"forge.yaml": "services: {a: {}}"}), nil, store.Snapshot{})
	if m["file"].Level != Fail || rep.Failures != 1 {
		t.Errorf("report = %+v", rep)
	}
}
