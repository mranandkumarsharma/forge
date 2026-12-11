package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mranandkumarsharma/forge/internal/domain"
)

func f(id string, sev domain.Severity, title string) domain.Finding {
	return domain.Finding{ID: id, Severity: sev, Title: title}
}

func TestDiff(t *testing.T) {
	n, set := Diff(map[string]string{}, []domain.Finding{
		f("a", domain.SeverityError, "Container api is unhealthy"),
		f("b", domain.SeverityWarning, "web is not listening on port 3000"),
		f("c", domain.SeverityInfo, "a note"),
	})
	if len(n) != 2 || n[0].Title != "Forge: error" || n[1].Message != "web is not listening on port 3000" || len(set) != 2 {
		t.Fatalf("first run: %+v %v", n, set)
	}
	// Same findings again: no repeat notifications.
	if n, _ := Diff(set, []domain.Finding{f("a", domain.SeverityError, "x"), f("b", domain.SeverityWarning, "y")}); len(n) != 0 {
		t.Fatalf("repeated: %+v", n)
	}
	// One resolved, one new.
	n, set = Diff(set, []domain.Finding{f("a", domain.SeverityError, "Container api is unhealthy"), f("d", domain.SeverityWarning, "disk low")})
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
