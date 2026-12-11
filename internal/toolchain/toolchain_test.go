package toolchain

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestSatisfies(t *testing.T) {
	for _, c := range []struct {
		version, constraint string
		ok, known           bool
	}{
		{"20.11.0", "20", true, true},
		{"20.11.0", "v20.11.0", true, true},
		{"20.11.0", "20.x", true, true},
		{"20.11.0", "18", false, true},
		{"20.11.0", ">=18 <21", true, true},
		{"22.0.0", ">= 18 < 21", false, true},
		{"22.1.0", "^18.0.0 || ^20 || >=22", true, true},
		{"20.5.0", ">20", false, true}, // npm: >20 means >=21.0.0
		{"20.5.0", "<=20", true, true},
		{"19.0.0", "18 - 20", true, true},
		{"21.0.0", "18 - 20", false, true},
		{"0.3.0", "^0.2.1", false, true},
		{"1.9.0", "^1.2.3", true, true},
		{"1.3.0", "~1.2.3", false, true},
		{"3.12.1", "~=3.10", true, true},
		{"3.11.0", "~=3.10.2", false, true},
		{"3.12.1", ">=3.10,<4", true, true},
		{"3.12.1", "==3.12.*", true, true},
		{"3.12.1", "!=3.12", false, true},
		{"1.27.5", ">=1.22rc1", true, true},
		{"20.0.0", "*", true, true},
		{"20.0.0", "lts/*", false, false}, // unknown is never a mismatch
		{"20.0.0", "", false, false},
		{"", ">=1", false, false},
	} {
		ok, known := Satisfies(c.version, c.constraint)
		if known != c.known || (known && ok != c.ok) {
			t.Errorf("Satisfies(%q, %q) = %v, %v; want %v, %v", c.version, c.constraint, ok, known, c.ok, c.known)
		}
	}
}

func write(t *testing.T, dir, name, body string) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestRequirements(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, ".nvmrc", "v20.11.0\n")
	write(t, dir, ".tool-versions", "# tools\ngolang 1.22.1\nterraform 1.0\n")
	write(t, dir, "package.json", `{"engines":{"node":">=18","npm":">=9"}}`)
	write(t, dir, "go.mod", "module x\n\ngo 1.23\n")
	write(t, dir, "pyproject.toml", "[project]\nrequires-python = \">=3.10\"\n")
	got := map[string]string{}
	for _, r := range Requirements(dir) {
		got[r.Tool+" "+r.Source] = r.Constraint
	}
	want := map[string]string{"node .nvmrc": "v20.11.0", "go .tool-versions": "1.22.1", "node package.json engines": ">=18", "go go.mod": ">=1.23", "python pyproject.toml": ">=3.10"}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
}

func TestFind(t *testing.T) {
	dir := t.TempDir()
	if v, err := Find(context.Background(), "go", dir); err != nil || parse(v.Version) == nil {
		t.Errorf("go = %+v, %v", v, err)
	}
	// The project's own interpreter is identified without running it.
	write(t, dir, ".venv/pyvenv.cfg", "home = /x\nversion = 3.11.4\n")
	if v, err := Find(context.Background(), "python", dir); err != nil || v.Version != "3.11.4" {
		t.Errorf("venv python = %+v, %v", v, err)
	}
}

// A repository must not be able to have its own "node" executed through a
// relative PATH entry.
func TestFindIgnoresRelativePath(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "bin/ruby", "#!/bin/sh\ntouch ran\necho 9.9.9\n")
	os.Chmod(filepath.Join(dir, "bin/ruby"), 0o700)
	t.Chdir(dir)
	t.Setenv("PATH", "bin")
	if v, err := Find(context.Background(), "ruby", dir); err == nil && v.Version == "9.9.9" {
		t.Error("ran a program from inside the project")
	}
	if _, err := os.Stat(filepath.Join(dir, "ran")); err == nil {
		t.Error("project file was executed")
	}
}
