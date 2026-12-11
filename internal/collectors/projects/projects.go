// Package projects discovers development projects under configured roots.
package projects

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/mranandkumarsharma/forge/internal/domain"
)

// Name is the collector's stable name.
const Name = "projects"

// Markers identify a project root, strongest first.
var Markers = []string{".git", "go.mod", "Cargo.toml", "pyproject.toml", "package.json", "Makefile"}

// Options bound discovery.
type Options struct {
	Roots    []string
	MaxDepth int      // directories below a root to descend
	Exclude  []string // directory names never entered
	// MaxDirs and Budget bound the walk; hitting either yields a partial
	// result with a warning.
	MaxDirs int
	Budget  time.Duration
}

var errStop = errors.New("stop")

// alwaysSkip are directories that are never projects, regardless of config.
// __MACOSX is created by macOS zip archives and mirrors the archived tree
// with AppleDouble metadata files, including fake .git directories.
var alwaysSkip = map[string]bool{"__MACOSX": true}

// Discover walks each root and returns project roots, sorted by path.
//
// A directory containing any marker is a project; Forge does not descend into
// it, so packages inside a monorepo are not reported as separate projects.
// Symlinks are never followed. Hidden directories other than markers are
// skipped.
func Discover(ctx context.Context, o Options) ([]domain.Project, []domain.Warning, error) {
	if o.MaxDirs <= 0 {
		o.MaxDirs = 50_000
	}
	if o.Budget <= 0 {
		o.Budget = 5 * time.Second
	}
	exclude := map[string]bool{}
	for _, e := range o.Exclude {
		exclude[e] = true
	}
	deadline := time.Now().Add(o.Budget)
	var (
		out        []domain.Project
		warns      []domain.Warning
		visited    int
		stopped    string
		unreadable int
	)

	for _, root := range o.Roots {
		if stopped != "" {
			break
		}
		info, err := os.Stat(root)
		if errors.Is(err, fs.ErrNotExist) {
			continue // missing roots are reported by `forge doctor`, not here
		}
		if err != nil || !info.IsDir() {
			warns = append(warns, domain.Warning{Kind: domain.WarnUnavailable, Message: fmt.Sprintf("project root %s unreadable: %v", root, err)})
			continue
		}
		rootDepth := depth(root)
		err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				unreadable++
				if d != nil && d.IsDir() && path != root {
					return fs.SkipDir
				}
				return nil
			}
			if !d.IsDir() {
				return nil
			}
			if path != root && (exclude[d.Name()] || d.Name()[0] == '.' || alwaysSkip[d.Name()]) {
				return fs.SkipDir
			}
			visited++
			if visited > o.MaxDirs {
				stopped = fmt.Sprintf("directory limit %d reached", o.MaxDirs)
				return errStop
			}
			if visited%256 == 0 {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if time.Now().After(deadline) {
					stopped = fmt.Sprintf("time budget %v exceeded", o.Budget)
					return errStop
				}
			}
			if markers := markersIn(path); len(markers) > 0 {
				out = append(out, domain.Project{Root: path, Markers: markers})
				return fs.SkipDir
			}
			if depth(path)-rootDepth >= o.MaxDepth {
				return fs.SkipDir
			}
			return nil
		})
		if err != nil && !errors.Is(err, errStop) {
			return nil, nil, err
		}
	}
	if stopped != "" {
		warns = append(warns, domain.Warning{Kind: domain.WarnTimeout, Message: "project discovery incomplete: " + stopped})
	}
	if unreadable > 0 {
		warns = append(warns, domain.Warning{Kind: domain.WarnPermissionDenied, Message: fmt.Sprintf("%d directories under project roots were unreadable", unreadable)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Root < out[j].Root })
	return dedupe(out), warns, nil
}

// markersIn returns the markers present in dir, in Markers order.
func markersIn(dir string) []string {
	var found []string
	for _, m := range Markers {
		if _, err := os.Lstat(filepath.Join(dir, m)); err == nil {
			found = append(found, m)
		}
	}
	return found
}

func depth(p string) int {
	n := 0
	for _, c := range filepath.Clean(p) {
		if c == filepath.Separator {
			n++
		}
	}
	return n
}

// dedupe drops projects found twice through overlapping roots.
func dedupe(ps []domain.Project) []domain.Project {
	out := ps[:0]
	for i, p := range ps {
		if i > 0 && ps[i-1].Root == p.Root {
			continue
		}
		out = append(out, p)
	}
	return out
}
