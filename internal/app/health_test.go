package app

import (
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/mranandkumarsharma/forge/internal/report"
	"github.com/mranandkumarsharma/forge/internal/rules"
)

// freePort returns a TCP port nothing is listening on.
func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	return port
}

func TestHealthAndExplain(t *testing.T) {
	missing := freePort(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	held := ln.Addr().(*net.TCPAddr).Port

	forgeHome(t, fmt.Sprintf(`expectations:
  - {name: api, port: %d}
  - {name: db, port: %d, owner: postgres}
`, missing, held))

	code, out, errs := run(t, "health", "--json")
	if code != ExitFindings {
		t.Fatalf("exit %d, want %d\n%s\n%s", code, ExitFindings, out, errs)
	}
	rep := decode[report.Health](t, out)
	ids := map[string]string{}
	for _, f := range rep.Findings {
		ids[f.RuleID] = f.ID
	}
	notListening, wrongOwner := ids[rules.RuleNotListening], ids[rules.RuleUnexpectedOwner]
	if notListening == "" || wrongOwner == "" {
		t.Fatalf("findings = %+v", rep.Findings)
	}

	// Same IDs on a second run.
	_, out, _ = run(t, "health", "--json")
	again := map[string]bool{}
	for _, f := range decode[report.Health](t, out).Findings {
		again[f.ID] = true
	}
	if !again[notListening] || !again[wrongOwner] {
		t.Errorf("finding IDs changed between runs")
	}

	// explain by short ID (the hash after the colon).
	short := wrongOwner[strings.LastIndex(wrongOwner, ":")+1:]
	code, out, errs = run(t, "explain", short)
	if code != ExitOK || !strings.Contains(out, "not db") || !strings.Contains(out, "seen in 2 snapshots") || !strings.Contains(out, "Evidence") {
		t.Fatalf("explain: exit %d\n%s\n%s", code, out, errs)
	}
	if code, _, errs := run(t, "explain", "000000"); code != ExitFailure || !strings.Contains(errs, "not found") {
		t.Errorf("unknown id: exit %d, %s", code, errs)
	}
	if code, _, _ := run(t, "explain"); code != ExitUsage {
		t.Errorf("no id: exit %d", code)
	}
}

func TestProjectsLinksOwnProcess(t *testing.T) {
	// The test process's working directory is this package directory, which
	// is inside the Forge repository: a project with a go.mod above it. Use
	// the package dir's parent tree as the root.
	forgeHome(t, "projects:\n  roots: [\""+repoRoot(t)+"/..\"]\n  max_depth: 1\n")
	code, out, errs := run(t, "projects", "--json", "--active")
	if code != ExitOK {
		t.Fatalf("exit %d: %s", code, errs)
	}
	rep := decode[report.Projects](t, out)
	for _, p := range rep.Projects {
		if p.Root == repoRoot(t) {
			for _, lp := range p.Processes {
				if lp.Name != "" && lp.Confidence != "" && lp.Evidence != "" {
					return
				}
			}
		}
	}
	t.Fatalf("test process not linked to the forge project: %+v", rep.Projects)
}

func TestHistoryCommand(t *testing.T) {
	forgeHome(t, "")
	if code, out, _ := run(t, "history"); code != ExitOK || !strings.Contains(out, "No snapshots") {
		t.Fatalf("empty: exit %d\n%s", code, out)
	}
	run(t, "ports")
	run(t, "ports")
	code, out, errs := run(t, "history", "--since", "1h")
	if code != ExitOK || !strings.Contains(out, "2 snapshot(s)") || !strings.Contains(out, "Listening TCP ports (") {
		t.Fatalf("exit %d\n%s\n%s", code, out, errs)
	}
	if code, _, _ := run(t, "history", "--since", "soon"); code != ExitUsage {
		t.Errorf("bad duration: exit %d", code)
	}
	for in, want := range map[string]time.Duration{"7d": 7 * 24 * time.Hour, "90m": 90 * time.Minute} {
		if got, err := parseSince(in); err != nil || got != want {
			t.Errorf("%s: %v %v", in, got, err)
		}
	}
}
