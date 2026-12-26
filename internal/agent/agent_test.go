package agent

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mranandkumarsharma/forge/internal/domain"
	"github.com/mranandkumarsharma/forge/internal/rules"
)

func f(id string, sev domain.Severity, title string) domain.Finding {
	return domain.Finding{ID: id, Severity: sev, Title: title}
}

func TestDiff(t *testing.T) {
	n, set := Diff(map[string]string{}, nil, []domain.Finding{
		f("a", domain.SeverityError, "Container api is unhealthy"),
		f("b", domain.SeverityWarning, "web is not listening on port 3000"),
		f("c", domain.SeverityInfo, "a note"),
	})
	if len(n) != 2 || n[0].Title != "Forge: error" || n[1].Message != "web is not listening on port 3000" || len(set) != 2 {
		t.Fatalf("first run: %+v %v", n, set)
	}
	// Same findings again: no repeat notifications.
	if n, _ := Diff(set, nil, []domain.Finding{f("a", domain.SeverityError, "x"), f("b", domain.SeverityWarning, "y")}); len(n) != 0 {
		t.Fatalf("repeated: %+v", n)
	}
	// One resolved, one new.
	n, set = Diff(set, nil, []domain.Finding{f("a", domain.SeverityError, "Container api is unhealthy"), f("d", domain.SeverityWarning, "disk low")})
	if len(n) != 2 || n[0].Message != "disk low" || n[1].Title != "Forge: resolved" || n[1].Message != "web is not listening on port 3000" || len(set) != 2 {
		t.Fatalf("change: %+v %v", n, set)
	}
}

func TestNotifyArgsCannotInject(t *testing.T) {
	evil := `x" & (do shell script "touch /tmp/pwned") & "`
	args := notifyArgs(Notification{Title: "Forge", Message: evil})
	script := strings.Join(args[:6], " ")
	if strings.Contains(script, "pwned") || args[len(args)-1] != evil {
		t.Fatalf("message spliced into the script: %v", args)
	}
}

func TestPlist(t *testing.T) {
	b, err := Plist("/Users/me/bin/forge", "/tmp/agent.log", map[string]string{"FORGE_HOME": "/x & y"})
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, want := range []string{"<key>Label</key>", "<string>dev.forge.agent</string>", "<string>/Users/me/bin/forge</string>",
		"<string>agent</string>", "<string>run</string>", "<key>StartInterval</key>", "<integer>60</integer>", "<true/>",
		"<key>FORGE_HOME</key>", "/x &amp; y"} {
		if !strings.Contains(s, want) {
			t.Errorf("plist missing %q:\n%s", want, s)
		}
	}
	if strings.Contains(s, "<true></true>") {
		t.Error("launchd rejects <true></true>; booleans must be self-closing")
	}
	if out, err := runPlutil(b); err != nil {
		t.Errorf("plutil rejects the plist: %v %s", err, out)
	}
}

func TestStateRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent.json")
	st, err := LoadState(path)
	if err != nil || len(st.Notified) != 0 {
		t.Fatal(st, err)
	}
	st.Notified["a"] = "x"
	st.LastRun = time.UnixMilli(5)
	if err := SaveState(path, st); err != nil {
		t.Fatal(err)
	}
	got, _ := LoadState(path)
	if got.Notified["a"] != "x" || !got.LastRun.Equal(st.LastRun) {
		t.Errorf("got %+v", got)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Errorf("mode %o", info.Mode().Perm())
	}
	os.WriteFile(path, []byte("{corrupt"), 0o600)
	if got, err := LoadState(path); err != nil || got.Notified == nil {
		t.Errorf("corrupt state: %+v %v", got, err)
	}
}

func TestTemporaryPath(t *testing.T) {
	for path, want := range map[string]bool{
		"/private/tmp/x/forge": true,
		"/tmp/forge":           true,
		"/var/folders/0b/abc/T/go-build123/forge": true,
		os.TempDir() + "forge":                    true,
		"/Users/me/bin/forge":                     false,
		"/usr/local/bin/forge":                    false,
	} {
		if got := TemporaryPath(path); got != want {
			t.Errorf("%s: %v, want %v", path, got, want)
		}
	}
}

// A check that fails finds nothing. That does not mean a problem is gone.
func TestFailedCheckResolvesNothing(t *testing.T) {
	prev := map[string]string{
		rules.RuleNotListening + ":1":    "web is not listening",
		rules.RuleUnexpectedOwner + ":1": "Port 5432 is held by x",
		rules.RuleContainerHealth + ":1": "Container api is unhealthy",
		rules.RuleDiskLow + ":1":         "Low disk space",
		rules.RuleMemoryPressure + ":1":  "Memory pressure is critical",
		rules.RuleHTTPUnhealthy + ":1":   "web fails its health check",
	}
	run := func(name string, kind domain.WarningKind) domain.CollectorRun {
		return domain.CollectorRun{Collector: name, Status: domain.RunFailed, FailKind: kind}
	}
	var all []domain.CollectorRun
	for _, name := range []string{"ports", "processes", "docker", "filesystems", "host", "http"} {
		all = append(all, run(name, domain.WarnTimeout))
	}
	if n, now := Diff(prev, all, nil); len(n) != 0 || len(now) != len(prev) {
		t.Errorf("every check failed: notified %+v, %d of %d problems kept", n, len(now), len(prev))
	}
	// Only the ports check failed: the others are really gone.
	n, now := Diff(prev, []domain.CollectorRun{run("ports", domain.WarnInternal), {Collector: "docker", Status: domain.RunPartial}}, nil)
	if len(n) != 3 || len(now) != 3 {
		t.Errorf("ports failed: notified %+v, kept %v", n, now)
	}
	// Docker was closed: its containers have no problem any more, but
	// nothing was repaired either.
	n, now = Diff(map[string]string{rules.RuleContainerHealth + ":1": "Container api is unhealthy"}, []domain.CollectorRun{run("docker", domain.WarnUnavailable)}, nil)
	if len(n) != 0 || len(now) != 0 {
		t.Errorf("Docker closed: notified %+v, kept %v", n, now)
	}
	// Without Docker at all, other problems can still be resolved.
	n, _ = Diff(map[string]string{rules.RuleUnexpectedOwner + ":1": "Port 5432 is held by x"}, []domain.CollectorRun{run("docker", domain.WarnUnavailable)}, nil)
	if len(n) != 1 {
		t.Errorf("no Docker: %+v", n)
	}
}

// Growth is something that happened, not a state that ends.
func TestGrowthIsNotResolved(t *testing.T) {
	if n, now := Diff(map[string]string{rules.RuleDirGrowth + ":1": "Caches grew by 2 GiB"}, nil, nil); len(n) != 0 || len(now) != 0 {
		t.Errorf("notified %+v, kept %v", n, now)
	}
}

// A message macOS did not take is sent again at the next check.
func TestFailedNotificationIsRepeated(t *testing.T) {
	notes, now := Diff(map[string]string{"old:1": "solved"}, nil, []domain.Finding{f("new:1", domain.SeverityError, "broken")})
	errs := Send(notes, now, func(Notification) error { return errors.New("no window server") })
	if len(errs) != 2 {
		t.Fatalf("errors = %v", errs)
	}
	if again, _ := Diff(now, nil, []domain.Finding{f("new:1", domain.SeverityError, "broken")}); len(again) != 2 {
		t.Errorf("next check sends %+v, want both again", again)
	}
}

// launchd needs a moment to let go of a job it was told to stop. Updating
// Forge in that moment must not end with the agent removed.
func TestInstallWaitsForLaunchd(t *testing.T) {
	old := launchctl
	defer func() { launchctl = old }()
	home := t.TempDir()
	var calls []string
	busy := 2
	launchctl = func(args ...string) ([]byte, error) {
		calls = append(calls, args[0])
		if args[0] == "bootstrap" && busy > 0 {
			busy--
			return []byte("Bootstrap failed: 5: Input/output error"), errors.New("exit status 5")
		}
		return nil, nil
	}
	path, err := Install(home, "/Users/me/bin/forge", "/tmp/log", nil)
	if err != nil {
		t.Fatalf("%v after %v", err, calls)
	}
	if _, err := os.Stat(path); err != nil {
		t.Error(err)
	}
	busy = 1000
	if _, err := Install(home, "/Users/me/bin/forge", "/tmp/log", nil); err == nil {
		t.Error("a lasting failure was not reported")
	}
	if _, err := os.Stat(path); err == nil {
		t.Error("a failed install left the job file behind")
	}
}
