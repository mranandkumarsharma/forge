package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAddAndRemoveExpectation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := AddExpectation(path, Expectation{Name: "web", Port: 3000, Project: "/u/code/web"}); err != nil {
		t.Fatal(err)
	}
	if err := AddExpectation(path, Expectation{Name: "db", Port: 5432, Owner: "docker"}); err != nil {
		t.Fatal(err)
	}
	l, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(l.Config.Expectations) != 2 || l.Config.Expectations[1].Owner != "docker" || l.Config.Expectations[0].Project != "/u/code/web" {
		t.Fatalf("expectations = %+v", l.Config.Expectations)
	}
	b, _ := os.ReadFile(path)
	if !strings.Contains(string(b), "Forge configuration") || !strings.Contains(string(b), "# Services you expect") {
		t.Error("comments from the default file were lost")
	}
	if err := AddExpectation(path, Expectation{Name: "web", Port: 1}); err == nil {
		t.Error("duplicate name accepted")
	}
	if err := RemoveExpectation(path, "web"); err != nil {
		t.Fatal(err)
	}
	l, _ = Load(path)
	if len(l.Config.Expectations) != 1 || l.Config.Expectations[0].Name != "db" {
		t.Fatalf("after remove: %+v", l.Config.Expectations)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Errorf("mode %o", info.Mode().Perm())
	}
}

func TestEditPreservesUserComments(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	os.WriteFile(path, []byte("# my notes\nprojects:\n  roots: [~/work] # where code lives\n"), 0o600)
	if err := AddExpectation(path, Expectation{Name: "api", Port: 8080}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	if !strings.Contains(string(b), "# my notes") || !strings.Contains(string(b), "# where code lives") {
		t.Fatalf("user comments lost:\n%s", b)
	}
}

func TestEditRefusesInvalidResult(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	os.WriteFile(path, []byte("projects:\n  max_depth: 4\n"), 0o600)
	if err := AddExpectation(path, Expectation{Name: "bad", Port: 70000}); err == nil {
		t.Fatal("invalid port written")
	}
	b, _ := os.ReadFile(path)
	if strings.Contains(string(b), "70000") {
		t.Fatal("file changed despite validation failure")
	}
}

func TestSetExpectationURL(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	AddExpectation(path, Expectation{Name: "web", Port: 3000})
	if err := SetExpectationURL(path, "web", "http://localhost:3000/health"); err != nil {
		t.Fatal(err)
	}
	l, _ := Load(path)
	if l.Config.Expectations[0].URL != "http://localhost:3000/health" {
		t.Fatalf("url = %q", l.Config.Expectations[0].URL)
	}
	if err := SetExpectationURL(path, "web", "http://example.com/"); err == nil {
		t.Error("remote URL written")
	}
	if err := SetExpectationURL(path, "web", ""); err != nil {
		t.Fatal(err)
	}
	if l, _ := Load(path); l.Config.Expectations[0].URL != "" {
		t.Error("url not cleared")
	}
}

// Many people keep their settings in one folder and link to them. The link
// must stay, and the edit must reach the real file.
func TestEditKeepsALinkedConfig(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "dotfiles", "forge.yaml")
	os.MkdirAll(filepath.Dir(real), 0o700)
	os.WriteFile(real, []byte("version: 1\n# my note\n"), 0o600)
	link := filepath.Join(dir, "config.yaml")
	os.Symlink(real, link)
	if err := AddExpectation(link, Expectation{Name: "web", Port: 3000}); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the link was replaced by a file: %v %v", info.Mode(), err)
	}
	if b, _ := os.ReadFile(real); !strings.Contains(string(b), "web") || !strings.Contains(string(b), "# my note") {
		t.Errorf("linked file = %q", b)
	}
}
