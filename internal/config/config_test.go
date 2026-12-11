package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadMissingUsesDefaults(t *testing.T) {
	l, err := Load(filepath.Join(t.TempDir(), "nope.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if l.Exists || l.Config.Projects.MaxDepth != 4 || l.Config.Retention.Days != 14 {
		t.Fatalf("unexpected defaults: %+v", l)
	}
	home, _ := os.UserHomeDir()
	for _, r := range l.Config.Projects.Roots {
		if r == home {
			t.Fatal("home directory must not be a default root")
		}
		if !filepath.IsAbs(r) {
			t.Fatalf("root not expanded: %s", r)
		}
	}
}

func TestLoadEmptyFile(t *testing.T) {
	l, err := Load(write(t, ""))
	if err != nil || !l.Exists || l.Config.Retention.Days != 14 {
		t.Fatalf("err=%v cfg=%+v", err, l.Config)
	}
}

func TestLoadValid(t *testing.T) {
	l, err := Load(write(t, `
projects:
  roots: [~/work]
  max_depth: 2
monitored_dirs:
  - path: /tmp/cache
    growth_threshold: 2GiB
expectations:
  - name: postgres
    port: 5432
    owner: docker
retention:
  days: 7
  max_db_size: 50MB
`))
	if err != nil {
		t.Fatal(err)
	}
	c := l.Config
	home, _ := os.UserHomeDir()
	if c.Projects.Roots[0] != filepath.Join(home, "work") || c.Projects.MaxDepth != 2 {
		t.Errorf("projects = %+v", c.Projects)
	}
	if c.MonitoredDirs[0].GrowthThreshold != 2<<30 {
		t.Errorf("threshold = %d", c.MonitoredDirs[0].GrowthThreshold)
	}
	if c.Retention.MaxDBSize != 50_000_000 || c.Retention.Days != 7 {
		t.Errorf("retention = %+v", c.Retention)
	}
	if len(l.Warnings) != 0 {
		t.Errorf("unexpected warnings: %v", l.Warnings)
	}
}

func TestUnknownKeysAreWarnings(t *testing.T) {
	l, err := Load(write(t, "retention:\n  days: 3\n  colour: blue\nextra: 1\n"))
	if err != nil {
		t.Fatal(err)
	}
	if l.Config.Retention.Days != 3 {
		t.Errorf("known field not applied: %d", l.Config.Retention.Days)
	}
	if len(l.Warnings) != 2 {
		t.Errorf("want 2 warnings, got %v", l.Warnings)
	}
}

func TestInvalidValues(t *testing.T) {
	cases := map[string]string{
		"port":      "expectations:\n  - name: a\n    port: 70000\n",
		"dup":       "expectations:\n  - {name: a, port: 1}\n  - {name: a, port: 2}\n",
		"noname":    "expectations:\n  - port: 80\n",
		"depth":     "projects:\n  max_depth: 0\n",
		"relative":  "projects:\n  roots: [code]\n",
		"size":      "retention:\n  max_db_size: lots\n",
		"threshold": "monitored_dirs:\n  - path: /x\n",
		"version":   "version: 99\n",
		"type":      "retention:\n  days: many\n",
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := Load(write(t, body)); err == nil {
				t.Fatal("expected error")
			}
		})
	}
}

func TestWorldReadableWarns(t *testing.T) {
	p := write(t, "")
	if err := os.Chmod(p, 0o644); err != nil {
		t.Fatal(err)
	}
	l, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(l.Warnings) != 1 || !strings.Contains(l.Warnings[0].Message, "chmod 600") {
		t.Fatalf("warnings = %v", l.Warnings)
	}
}

func TestWriteDefaultRoundTrip(t *testing.T) {
	p := filepath.Join(t.TempDir(), "sub", "config.yaml")
	if err := WriteDefault(p); err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(p)
	if info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %o", info.Mode().Perm())
	}
	l, err := Load(p)
	if err != nil || len(l.Warnings) != 0 {
		t.Fatalf("default file does not load cleanly: err=%v warnings=%v", err, l.Warnings)
	}
	if err := WriteDefault(p); err == nil {
		t.Fatal("WriteDefault overwrote an existing file")
	}
}

func TestParseByteSize(t *testing.T) {
	good := map[string]ByteSize{"0": 0, "1024": 1024, "1KiB": 1024, "2GiB": 2 << 30, "1.5MiB": 3 << 19, "10MB": 10_000_000, "7B": 7}
	for in, want := range good {
		if got, err := ParseByteSize(in); err != nil || got != want {
			t.Errorf("%q: got %d, %v; want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"", "MiB", "-1", "1XB", "abc"} {
		if _, err := ParseByteSize(in); err == nil {
			t.Errorf("%q: expected error", in)
		}
	}
	if s := ByteSize(200 << 20).String(); s != "200MiB" {
		t.Errorf("String() = %s", s)
	}
}

func TestExpectationURLMustBeLocal(t *testing.T) {
	if _, err := Load(write(t, "expectations:\n  - {name: a, port: 80, url: \"http://example.com/health\"}\n")); err == nil {
		t.Error("remote health URL accepted")
	}
	l, err := Load(write(t, "expectations:\n  - {name: a, port: 80, url: \"http://localhost/health\"}\n"))
	if err != nil || l.Config.Expectations[0].URL != "http://localhost/health" {
		t.Errorf("local URL: %v %+v", err, l.Config.Expectations)
	}
}
