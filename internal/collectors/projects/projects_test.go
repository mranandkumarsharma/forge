package projects

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func mk(t *testing.T, root string, files ...string) {
	t.Helper()
	for _, f := range files {
		p := filepath.Join(root, f)
		if strings.HasSuffix(f, "/") {
			os.MkdirAll(p, 0o700)
			continue
		}
		os.MkdirAll(filepath.Dir(p), 0o700)
		os.WriteFile(p, nil, 0o600)
	}
}

func roots(t *testing.T, o Options) []string {
	t.Helper()
	ps, _, err := Discover(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, p := range ps {
		out = append(out, filepath.Base(p.Root)+":"+strings.Join(p.Markers, ","))
	}
	return out
}

func TestDiscover(t *testing.T) {
	root := t.TempDir()
	mk(t, root,
		"api/.git/", "api/go.mod", "api/web/package.json", // monorepo: only api reported
		"tools/scripts/Makefile",        // depth 2
		"deep/a/b/c/d/go.mod",           // beyond max depth
		"notes/readme.txt",              // not a project
		"node_modules/lib/package.json", // excluded
		".hidden/proj/go.mod",           // hidden dir skipped
		"__MACOSX/api/.git/",            // zip metadata, never a project
	)
	// Symlink to a project elsewhere: not followed.
	other := t.TempDir()
	mk(t, other, "ext/go.mod")
	os.Symlink(filepath.Join(other, "ext"), filepath.Join(root, "linked"))

	got := roots(t, Options{Roots: []string{root, root}, MaxDepth: 3, Exclude: []string{"node_modules"}})
	want := []string{"api:.git,go.mod", "scripts:Makefile"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestMissingRootIsSilent(t *testing.T) {
	ps, warns, err := Discover(context.Background(), Options{Roots: []string{"/nonexistent/forge-test"}, MaxDepth: 2})
	if err != nil || len(ps) != 0 || len(warns) != 0 {
		t.Fatalf("ps=%v warns=%v err=%v", ps, warns, err)
	}
}

func TestLimits(t *testing.T) {
	root := t.TempDir()
	for i := 0; i < 30; i++ {
		mk(t, root, filepath.Join("d", string(rune('a'+i%26))+string(rune('a'+i/26)))+"/")
	}
	_, warns, err := Discover(context.Background(), Options{Roots: []string{root}, MaxDepth: 5, MaxDirs: 5, Budget: time.Minute})
	if err != nil || len(warns) != 1 || !strings.Contains(warns[0].Message, "incomplete") {
		t.Fatalf("warns=%v err=%v", warns, err)
	}
}

func TestUnreadableDir(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip()
	}
	root := t.TempDir()
	mk(t, root, "locked/proj/go.mod", "ok/go.mod")
	os.Chmod(filepath.Join(root, "locked"), 0)
	defer os.Chmod(filepath.Join(root, "locked"), 0o700)
	ps, warns, err := Discover(context.Background(), Options{Roots: []string{root}, MaxDepth: 3})
	if err != nil || len(ps) != 1 || len(warns) != 1 {
		t.Fatalf("ps=%v warns=%v err=%v", ps, warns, err)
	}
}
