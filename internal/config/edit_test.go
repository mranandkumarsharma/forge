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
