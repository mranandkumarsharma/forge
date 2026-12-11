package app

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mranandkumarsharma/forge/internal/projcheck"
)

// TestEnvironmentLifecycle drives real processes through up, status, diff,
// and down with the CLI entry point.
func TestEnvironmentLifecycle(t *testing.T) {
	forgeHome(t, "")
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	root := t.TempDir()
	file := fmt.Sprintf(`name: demo
services:
  prepare: {run: echo ran >> prepared, once: true}
  web:
    run: sh -c 'python3 -I -m http.server %d --bind 127.0.0.1; true'
    url: http://127.0.0.1:%d/
    port: %d
    depends_on: [prepare]
`, port, port, port)
	if err := os.WriteFile(filepath.Join(root, "forge.yaml"), []byte(file), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { run(t, "down", "-C", root, "--yes") })

	if code, _, errs := run(t, "up", "-C", root); code != ExitUsage || !strings.Contains(errs, "nothing was changed") {
		t.Errorf("without a terminal or --yes: exit %d, %s", code, errs)
	}
	if code, out, _ := run(t, "up", "-C", root, "--dry-run"); code != ExitOK || !strings.Contains(out, "echo ran >> prepared") {
		t.Errorf("dry run: exit %d, %s", code, out)
	}
	if _, err := os.Stat(filepath.Join(root, "prepared")); err == nil {
		t.Fatal("something ran before confirmation")
	}
	if code, _, _ := run(t, "status", "-C", root); code != ExitFindings {
		t.Errorf("status while stopped: exit %d", code)
	}
	if code, out, errs := run(t, "up", "-C", root, "--yes"); code != ExitOK || !strings.Contains(out, "saved as state") {
		t.Fatalf("up: exit %d\n%s%s", code, out, errs)
	}
	code, out, _ := run(t, "status", "-C", root, "--json")
	if rep := decode[StatusReport](t, out); code != ExitOK || !rep.Up || len(rep.Services) != 2 {
		t.Errorf("status: exit %d, %+v", code, rep)
	}
	if code, out, _ := run(t, "up", "-C", root, "--yes"); code != ExitOK || !strings.Contains(out, "already running") {
		t.Errorf("second up: exit %d, %s", code, out)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "prepared")); string(b) != "ran\n" {
		t.Errorf("prepare ran %q", b)
	}
	if code, out, errs := run(t, "down", "web", "-C", root, "--yes"); code != ExitOK || !strings.Contains(out, "exited") {
		t.Fatalf("down: exit %d\n%s%s", code, out, errs)
	}
	if c, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port)); err == nil {
		c.Close()
		t.Error("the server child outlived down")
	}

	os.WriteFile(filepath.Join(root, ".nvmrc"), []byte("20\n"), 0o600)
	code, out, errs := run(t, "diff", "-C", root, "--json")
	if code != ExitOK {
		t.Fatalf("diff: exit %d, %s", code, errs)
	}
	seen := map[string]bool{}
	for _, c := range decode[DiffReport](t, out).Changes {
		seen[c.Kind+" "+c.Subject] = true
	}
	if !seen["file .nvmrc"] || !seen["service web"] || !seen[fmt.Sprintf("port %d", port)] {
		t.Errorf("changes = %v", seen)
	}
}

func TestDiffAndMark(t *testing.T) {
	forgeHome(t, "")
	root := t.TempDir()
	if code, _, errs := run(t, "diff", "-C", root); code != ExitFailure || !strings.Contains(errs, "no saved state") {
		t.Errorf("exit %d, %s", code, errs)
	}
	for i, want := range []string{"Saved state 1", "Nothing changed since state 1"} {
		if code, out, errs := run(t, "mark", "-C", root, "--note", "ok"); code != ExitOK || !strings.Contains(out, want) {
			t.Errorf("mark %d: exit %d, %s%s", i, code, out, errs)
		}
	}
	if code, out, _ := run(t, "diff", "-C", root); code != ExitOK || !strings.Contains(out, "Nothing Forge records has changed") {
		t.Errorf("exit %d, %s", code, out)
	}
	if code, _, errs := run(t, "diff", "-C", root, "--state", "77"); code != ExitFailure || !strings.Contains(errs, "no saved state 77") {
		t.Errorf("exit %d, %s", code, errs)
	}
}

func TestCheckAndInit(t *testing.T) {
	forgeHome(t, "")
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "Procfile"), []byte("web: sleep 100\n"), 0o600)
	os.WriteFile(filepath.Join(root, ".env.example"), []byte("TOKEN=\n"), 0o600)
	code, out, _ := run(t, "check", "-C", root, "--json")
	if rep := decode[projcheck.Report](t, out); code != ExitFindings || rep.Failures != 1 {
		t.Errorf("exit %d, %+v", code, rep)
	}
	if code, _, _ := run(t, "check", "-C", root, "--fix", "--yes"); code != ExitOK {
		t.Errorf("fix: exit %d", code)
	}
	if code, out, _ := run(t, "check", "-C", root); code != ExitOK {
		t.Errorf("after the fix: exit %d, %s", code, out)
	}
	if code, _, errs := run(t, "up", "-C", root); code != ExitFailure || !strings.Contains(errs, "forge init") {
		t.Errorf("no file: exit %d, %s", code, errs)
	}
	if code, _, _ := run(t, "init", "-C", root); code != ExitOK {
		t.Errorf("init: exit %d", code)
	}
	if _, err := os.Stat(filepath.Join(root, "forge.yaml")); err == nil {
		t.Error("init wrote a file without --write")
	}
	if code, _, _ := run(t, "init", "-C", root, "--write"); code != ExitOK {
		t.Errorf("init --write: exit %d", code)
	}
	if code, _, errs := run(t, "init", "-C", root, "--write"); code != ExitFailure || !strings.Contains(errs, "was not changed") {
		t.Errorf("second init: exit %d, %s", code, errs)
	}
}
