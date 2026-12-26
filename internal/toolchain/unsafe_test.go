package toolchain

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestPipesAreNotRead(t *testing.T) {
	for _, name := range []string{".nvmrc", ".tool-versions", "package.json", "go.mod", "pyproject.toml"} {
		dir := t.TempDir()
		if err := syscall.Mkfifo(filepath.Join(dir, name), 0o600); err != nil {
			t.Fatal(err)
		}
		done := make(chan struct{})
		go func() { Requirements(dir); close(done) }()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Errorf("Requirements blocked on %s", name)
		}
	}
}

// A first release prints no dots: `openjdk version "25" 2025-09-16`.
func TestJavaVersions(t *testing.T) {
	for out, want := range map[string]string{
		"openjdk version \"25\" 2025-09-16\nOpenJDK Runtime Environment (build 25+36-3489)\n": "25",
		"openjdk version \"17.0.9\" 2023-10-17\n":                                             "17.0.9",
		"java version \"1.8.0_392\"\nJava(TM) SE Runtime Environment\n":                       "8.0",
	} {
		if got := versionIn("java", out); got != want {
			t.Errorf("java version in %q = %q, want %q", out, got, want)
		}
	}
	if got := versionIn("go", "go version go1.27.1 darwin/arm64"); got != "1.27.1" {
		t.Errorf("go version = %q", got)
	}
}

// Java 8 calls itself 1.8, and version files use either name.
func TestJava8Names(t *testing.T) {
	for _, file := range []string{"8", "1.8"} {
		dir := t.TempDir()
		os.WriteFile(filepath.Join(dir, ".java-version"), []byte(file+"\n"), 0o600)
		reqs := Requirements(dir)
		if len(reqs) != 1 {
			t.Fatalf("requirements = %+v", reqs)
		}
		if ok, known := Satisfies(versionIn("java", `java version "1.8.0_392"`), reqs[0].Constraint); !ok || !known {
			t.Errorf(".java-version %q: Java 1.8.0 refused (constraint %q)", file, reqs[0].Constraint)
		}
	}
	for constraint, want := range map[string]bool{"1.8": true, ">=1.8": true, ">=1.8 <11": true, ">=11": false, "11": false} {
		r := Require("java", constraint, "forge.yaml")
		if ok, known := Satisfies(versionIn("java", `java version "1.8.0_392"`), r.Constraint); ok != want || !known {
			t.Errorf("Java 1.8.0 with %q (%q): %v %v, want %v", constraint, r.Constraint, ok, known, want)
		}
	}
}
