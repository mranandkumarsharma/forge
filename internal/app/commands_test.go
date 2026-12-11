package app

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/mranandkumarsharma/forge/internal/platform"
	"github.com/mranandkumarsharma/forge/internal/report"
)

func forgeHome(t *testing.T, config string) string {
	t.Helper()
	if runtime.GOOS != "darwin" {
		t.Skip("collectors are macOS only")
	}
	home := t.TempDir()
	t.Setenv(platform.EnvHome, home)
	if config != "" {
		if err := os.WriteFile(filepath.Join(home, "config.yaml"), []byte(config), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return home
}

func decode[T any](t *testing.T, out string) T {
	t.Helper()
	var env struct {
		SchemaVersion int `json:"schema_version"`
		Data          T   `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out)
	}
	if env.SchemaVersion != 1 {
		t.Fatalf("schema_version = %d", env.SchemaVersion)
	}
	return env.Data
}

func TestInspectJSON(t *testing.T) {
	forgeHome(t, "")
	code, out, errs := run(t, "inspect", "--json", "--top", "3")
	if code != ExitOK {
		t.Fatalf("exit %d: %s", code, errs)
	}
	rep := decode[report.Inspect](t, out)
	if rep.SnapshotID == 0 || rep.Host == nil || rep.ProcessCount < 10 || len(rep.TopCPU) != 3 || len(rep.TopMemory) != 3 {
		t.Fatalf("report = %+v", rep)
	}
	for i := 1; i < len(rep.TopMemory); i++ {
		if *rep.TopMemory[i].RSSBytes > *rep.TopMemory[i-1].RSSBytes {
			t.Error("top memory not sorted descending")
		}
	}
	if len(rep.Collectors) != 5 { // host, processes, ports, filesystems, docker
		t.Errorf("collectors = %+v", rep.Collectors)
	}
}

func TestPortsFindsOwnListener(t *testing.T) {
	forgeHome(t, "")
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port

	code, out, errs := run(t, "ports", "--json", "--port", fmt.Sprint(port))
	if code != ExitOK {
		t.Fatalf("exit %d: %s", code, errs)
	}
	rep := decode[report.Ports](t, out)
	if len(rep.Listeners) != 1 {
		t.Fatalf("listeners = %+v", rep.Listeners)
	}
	l := rep.Listeners[0]
	if l.PID == nil || *l.PID != os.Getpid() || l.User == nil || *l.User != "you" || l.ProcessName == nil {
		t.Errorf("listener = %+v", l)
	}

	code, out, _ = run(t, "ports", "--port", "1") // nothing listens on tcpmux
	if code != ExitOK || !strings.Contains(out, "Nothing is listening on port 1") {
		t.Errorf("exit %d: %s", code, out)
	}
	if code, _, _ := run(t, "ports", "--port", "70000"); code != ExitUsage {
		t.Errorf("bad port: exit %d", code)
	}
}

func TestDiskMeasuresMonitoredDirs(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "f"), make([]byte, 50_000), 0o600)
	forgeHome(t, fmt.Sprintf("monitored_dirs:\n  - path: %s\n    growth_threshold: 1GiB\n  - path: %s/missing\n    growth_threshold: 1GiB\n", dir, dir))

	code, out, errs := run(t, "disk", "--json")
	if code != ExitOK {
		t.Fatalf("exit %d: %s", code, errs)
	}
	rep := decode[report.Disk](t, out)
	if len(rep.Filesystems) == 0 || len(rep.Directories) != 1 || rep.Directories[0].Files != 1 || rep.Directories[0].AllocatedBytes < 50_000 {
		t.Fatalf("report = %+v", rep)
	}
	missingWarned := false
	for _, r := range rep.Collectors {
		for _, w := range r.Warnings {
			missingWarned = missingWarned || strings.Contains(w.Message, "missing")
		}
	}
	if !missingWarned {
		t.Error("missing monitored dir not reported")
	}
}

func TestCommandsFailOnBadConfig(t *testing.T) {
	forgeHome(t, "retention:\n  days: 0\n")
	for _, cmd := range []string{"inspect", "ports", "disk"} {
		if code, _, errs := run(t, cmd); code != ExitFailure || !strings.Contains(errs, "retention.days") {
			t.Errorf("%s: exit %d, stderr %q", cmd, code, errs)
		}
	}
}

// repoRoot is the Forge repository root (tests run in internal/app).
func repoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Dir(filepath.Dir(wd))
}
