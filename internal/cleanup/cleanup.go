// Package cleanup finds space that can be reclaimed safely: dependency
// folders, unused Docker data, and caches that tools rebuild on demand.
// Scanning only reads. Removal happens through internal/actions after the
// user confirms; files are moved to the Trash, never deleted in place.
package cleanup

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/mranandkumarsharma/forge/internal/actions"
	"github.com/mranandkumarsharma/forge/internal/collectors/docker"
	"github.com/mranandkumarsharma/forge/internal/collectors/filesystem"
	"github.com/mranandkumarsharma/forge/internal/domain"
)

// Kinds of candidates.
const (
	KindDeps       = "dependencies" // node_modules
	KindCache      = "cache"
	KindImage      = "docker-image"
	KindVolume     = "docker-volume"
	KindBuildCache = "docker-build-cache"
)

// Candidate is something that can be removed.
type Candidate struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	Title    string `json:"title"`
	Path     string `json:"path,omitempty"`
	Ref      string `json:"ref,omitempty"` // image ID or volume name
	Bytes    uint64 `json:"bytes"`
	Complete bool   `json:"complete"` // false: size is a lower bound
	Why      string `json:"why"`      // why removing it is safe
	Warning  string `json:"warning,omitempty"`
}

// Scan is the result of one scan.
type Scan struct {
	At         time.Time   `json:"at"`
	Candidates []Candidate `json:"candidates"`
	Total      uint64      `json:"total_bytes"`
	Notes      []string    `json:"notes"`
}

// knownCaches are caches their tools rebuild automatically, relative to home.
var knownCaches = []struct{ rel, title, why string }{
	{"Library/Caches/go-build", "Go build cache", "Go rebuilds it on the next build (same as `go clean -cache`)."},
	{"go/pkg/mod", "Go module cache", "Go downloads modules again when needed (same as `go clean -modcache`)."},
	{".npm/_cacache", "npm cache", "npm downloads packages again when needed (same as `npm cache clean --force`)."},
	{"Library/Caches/pip", "pip cache", "pip downloads packages again when needed (same as `pip cache purge`)."},
	{"Library/Caches/Yarn", "Yarn cache", "Yarn downloads packages again when needed (same as `yarn cache clean`)."},
	{"Library/pnpm/store", "pnpm store", "pnpm downloads packages again when needed (same as `pnpm store prune`, but complete)."},
	{".cargo/registry/cache", "Cargo download cache", "Cargo downloads crates again when needed."},
	{"Library/Caches/Homebrew", "Homebrew downloads", "Old bottle downloads (same as `brew cleanup`)."},
	{"Library/Developer/Xcode/DerivedData", "Xcode DerivedData", "Xcode rebuilds it; the next build of each project is slower."},
}

// Scanner runs scans and remembers the last one so removals refer to it.
type Scanner struct {
	Home   string
	Docker *docker.Control // nil: skip Docker
	Limits filesystem.WalkLimits

	mu   sync.Mutex
	last Scan
}

// Run scans projects and caches. activeProjects marks projects with running
// processes, so their node_modules come with a warning.
func (s *Scanner) Run(ctx context.Context, projects []domain.Project, activeProjects map[string]bool, d *domain.Docker) Scan {
	scan := Scan{At: time.Now(), Candidates: []Candidate{}, Notes: []string{}}
	lim := s.Limits
	if lim.Budget == 0 {
		lim = filesystem.WalkLimits{MaxEntries: 2_000_000, Budget: 15 * time.Second}
	}
	measure := func(path string) (uint64, bool, bool) {
		info, err := os.Lstat(path)
		if err != nil || !info.IsDir() { // missing, or a symlink: never followed
			return 0, false, false
		}
		u, err := filesystem.Measure(ctx, path, lim)
		if err != nil {
			return 0, false, false
		}
		return u.AllocatedBytes, u.Complete, true
	}

	for _, p := range projects {
		nm := filepath.Join(p.Root, "node_modules")
		if b, complete, ok := measure(nm); ok && b > 0 {
			c := Candidate{Kind: KindDeps, Path: nm, Bytes: b, Complete: complete,
				Title: "node_modules in " + filepath.Base(p.Root),
				Why:   "Recreated by `npm install` (or yarn/pnpm) from the lockfile."}
			if activeProjects[p.Root] {
				c.Warning = filepath.Base(p.Root) + " is running now; its dev server may break until you reinstall."
			}
			scan.Candidates = append(scan.Candidates, c)
		}
	}
	for _, kc := range knownCaches {
		path := filepath.Join(s.Home, kc.rel)
		if b, complete, ok := measure(path); ok && b > 0 {
			scan.Candidates = append(scan.Candidates, Candidate{Kind: KindCache, Path: path, Bytes: b, Complete: complete, Title: kc.title, Why: kc.why})
		}
	}
	if s.Docker != nil && d != nil {
		if du, err := s.Docker.DiskUsage(ctx); err != nil {
			scan.Notes = append(scan.Notes, "Docker sizes unavailable: "+err.Error())
		} else {
			scan.Candidates = append(scan.Candidates, dockerCandidates(du)...)
		}
	}
	for i := range scan.Candidates {
		c := &scan.Candidates[i]
		sum := sha256.Sum256([]byte(c.Kind + "\x00" + c.Path + "\x00" + c.Ref))
		c.ID = hex.EncodeToString(sum[:6])
		scan.Total += c.Bytes
	}
	sort.SliceStable(scan.Candidates, func(i, j int) bool { return scan.Candidates[i].Bytes > scan.Candidates[j].Bytes })
	scan.Notes = append(scan.Notes, "Files are moved to the Trash. Empty the Trash to actually free the space.")
	s.mu.Lock()
	s.last = scan
	s.mu.Unlock()
	return scan
}

func dockerCandidates(du docker.DiskUsage) []Candidate {
	var out []Candidate
	for _, im := range du.Images {
		if im.Containers != 0 { // used by a container (or unknown): keep
			continue
		}
		name := "untagged image " + shortID(im.ID)
		if len(im.RepoTags) > 0 && im.RepoTags[0] != "<none>:<none>" {
			name = "image " + strings.Join(im.RepoTags, ", ")
		}
		// Shared layers stay while other images use them.
		out = append(out, Candidate{Kind: KindImage, Ref: im.ID, Bytes: uint64(max(im.Size-im.SharedSize, 0)), Complete: true,
			Title: "Unused " + name, Why: "No container uses it; `docker pull` brings it back."})
	}
	for _, v := range du.Volumes {
		if v.UsageData == nil || v.UsageData.RefCount != 0 {
			continue
		}
		out = append(out, Candidate{Kind: KindVolume, Ref: v.Name, Bytes: uint64(max(v.UsageData.Size, 0)), Complete: v.UsageData.Size >= 0,
			Title:   "Unused volume " + v.Name,
			Why:     "No container mounts it.",
			Warning: "Volumes can hold data (for example a database). Removing it deletes that data permanently; Docker volumes cannot go to the Trash."})
	}
	var cache int64
	for _, b := range du.BuildCache {
		if !b.InUse && !b.Shared {
			cache += b.Size
		}
	}
	if cache > 0 {
		out = append(out, Candidate{Kind: KindBuildCache, Bytes: uint64(cache), Complete: true,
			Title: "Docker build cache", Why: "Rebuilt by the next `docker build` (same as `docker builder prune`)."})
	}
	return out
}

// Last returns the most recent scan.
func (s *Scanner) Last() Scan {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.last
}

// Items turns candidate IDs from the last scan into action steps.
func (s *Scanner) Items(ctx context.Context, ids []string) ([]actions.CleanupItem, error) {
	last := s.Last()
	byID := map[string]Candidate{}
	for _, c := range last.Candidates {
		byID[c.ID] = c
	}
	if len(ids) == 0 {
		return nil, fmt.Errorf("%w: nothing selected", actions.ErrRefused)
	}
	var items []actions.CleanupItem
	for _, id := range ids {
		c, ok := byID[id]
		if !ok {
			return nil, fmt.Errorf("%w: candidate %s is not in the last scan; scan again", actions.ErrRefused, id)
		}
		items = append(items, s.item(c))
	}
	return items, nil
}

func (s *Scanner) item(c Candidate) actions.CleanupItem {
	size := human(c.Bytes)
	switch c.Kind {
	case KindImage:
		return actions.CleanupItem{Describe: fmt.Sprintf("Remove %s (%s)", strings.TrimPrefix(c.Title, "Unused "), size),
			Verify: func(context.Context) error { return nil }, // the engine refuses images still in use
			Run:    func(ctx context.Context) (string, error) { return "removed", s.Docker.RemoveImage(ctx, c.Ref) }}
	case KindVolume:
		return actions.CleanupItem{Describe: fmt.Sprintf("Permanently delete Docker volume %s (%s)", c.Ref, size), Warning: c.Warning,
			Verify: func(context.Context) error { return nil }, // the engine refuses volumes still in use
			Run:    func(ctx context.Context) (string, error) { return "deleted", s.Docker.RemoveVolume(ctx, c.Ref) }}
	case KindBuildCache:
		return actions.CleanupItem{Describe: fmt.Sprintf("Prune Docker build cache (%s)", size),
			Verify: func(context.Context) error { return nil },
			Run:    func(ctx context.Context) (string, error) { return "pruned", s.Docker.PruneBuildCache(ctx) }}
	}
	return actions.CleanupItem{
		Describe: fmt.Sprintf("Move %s to the Trash (%s): %s", c.Title, size, c.Path),
		Warning:  c.Warning,
		Verify: func(context.Context) error {
			info, err := os.Lstat(c.Path)
			if err != nil {
				return fmt.Errorf("%s no longer exists", c.Path)
			}
			if !info.IsDir() {
				return fmt.Errorf("%s is no longer a directory", c.Path)
			}
			return nil
		},
		Run: func(context.Context) (string, error) {
			dest, err := Trash(s.Home, c.Path)
			if err != nil {
				return "", err
			}
			return "moved to " + dest, nil
		},
	}
}

// Trash moves path into ~/.Trash under a unique name and returns the new
// path. It fails rather than copying when the Trash is on another volume.
func Trash(home, path string) (string, error) {
	trash := filepath.Join(home, ".Trash")
	if err := os.MkdirAll(trash, 0o700); err != nil {
		return "", err
	}
	base := filepath.Base(path)
	if base == "node_modules" { // keep which project it came from
		base = filepath.Base(filepath.Dir(path)) + " node_modules"
	}
	dest := filepath.Join(trash, base)
	for i := 2; ; i++ {
		_, err := os.Lstat(dest)
		if errors.Is(err, fs.ErrNotExist) {
			break
		}
		if err != nil {
			return "", fmt.Errorf("the Trash is not accessible: %w", err)
		}
		dest = filepath.Join(trash, fmt.Sprintf("%s %d", base, i))
	}
	if err := os.Rename(path, dest); err != nil {
		var le *os.LinkError
		if errors.As(err, &le) && strings.Contains(le.Err.Error(), "cross-device") {
			return "", fmt.Errorf("%s is on another volume than the Trash; remove it in Finder instead", path)
		}
		return "", err
	}
	return dest, nil
}

func shortID(id string) string {
	id = strings.TrimPrefix(id, "sha256:")
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

func human(n uint64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := uint64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}
