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
// skipped. Each directory is read once: markers are found in its listing.
func Discover(ctx context.Context, o Options) ([]domain.Project, []domain.Warning, error) {
	if o.MaxDirs <= 0 {
		o.MaxDirs = 50_000
	}
	if o.Budget <= 0 {
		o.Budget = 5 * time.Second
	}
	w := walker{opts: o, exclude: map[string]bool{}, deadline: time.Now().Add(o.Budget)}
	for _, e := range o.Exclude {
		w.exclude[e] = true
	}
	var warns []domain.Warning
	for _, root := range o.Roots {
		if w.stopped != "" {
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
		if err := w.visit(ctx, filepath.Clean(root), 0); err != nil && !errors.Is(err, errStop) {
			return nil, nil, err
		}
	}
	if w.stopped != "" {
		warns = append(warns, domain.Warning{Kind: domain.WarnTimeout, Message: "project discovery incomplete: " + w.stopped})
	}
	if w.unreadable > 0 {
		warns = append(warns, domain.Warning{Kind: domain.WarnPermissionDenied, Message: fmt.Sprintf("%d directories under project roots were unreadable", w.unreadable)})
	}
	sort.Slice(w.found, func(i, j int) bool { return w.found[i].Root < w.found[j].Root })
	return dedupe(w.found), warns, nil
}

type walker struct {
	opts       Options
	exclude    map[string]bool
	deadline   time.Time
	found      []domain.Project
	visited    int
	unreadable int
	stopped    string
}

func (w *walker) visit(ctx context.Context, dir string, depth int) error {
	w.visited++
	if w.visited > w.opts.MaxDirs {
		w.stopped = fmt.Sprintf("directory limit %d reached", w.opts.MaxDirs)
		return errStop
	}
	if w.visited%256 == 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		if time.Now().After(w.deadline) {
			w.stopped = fmt.Sprintf("time budget %v exceeded", w.opts.Budget)
			return errStop
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		w.unreadable++
		return nil
	}
	present := map[string]bool{}
	for _, e := range entries {
		present[e.Name()] = true
	}
	var markers []string
	for _, m := range Markers {
		if present[m] {
			markers = append(markers, m)
		}
	}
	if len(markers) > 0 {
		w.found = append(w.found, domain.Project{Root: dir, Markers: markers})
		return nil
	}
	if depth >= w.opts.MaxDepth {
		return nil
	}
	for _, e := range entries {
		name := e.Name()
		// Type() comes from the directory listing: symlinks are not
		// directories here, so they are never followed.
		if !e.IsDir() || name[0] == '.' || w.exclude[name] || alwaysSkip[name] {
			continue
		}
		if err := w.visit(ctx, filepath.Join(dir, name), depth+1); err != nil {
			return err
		}
	}
	return nil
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
