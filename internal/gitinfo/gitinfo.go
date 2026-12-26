// Package gitinfo reads a repository's branch and change count, read-only.
package gitinfo

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/mranandkumarsharma/forge/internal/safefile"
)

// Info is a repository's state. Changes is nil when not measured.
type Info struct {
	Branch   string `json:"branch,omitempty"` // empty when not a git repo
	Detached bool   `json:"detached,omitempty"`
	Changes  *int   `json:"changes"` // modified, added, deleted, untracked files
}

// maxRef bounds .git files, which hold one short line.
const maxRef = 64 << 10

// Branch reads the current branch from .git/HEAD without running git.
func Branch(root string) (branch string, detached bool) {
	gitDir := filepath.Join(root, ".git")
	if b, err := safefile.Read(gitDir, maxRef); err == nil { // worktree or submodule: "gitdir: <path>"
		if d, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "gitdir: "); ok {
			if !filepath.IsAbs(d) {
				d = filepath.Join(root, d)
			}
			gitDir = d
		}
	}
	head, err := safefile.Read(filepath.Join(gitDir, "HEAD"), maxRef)
	if err != nil {
		return "", false
	}
	h := strings.TrimSpace(string(head))
	if ref, ok := strings.CutPrefix(h, "ref: refs/heads/"); ok {
		return ref, false
	}
	if len(h) >= 7 {
		return h[:7], true
	}
	return "", false
}

// DefaultTTL is how long a count is reused: a page that refreshes every two
// seconds must not run git each time.
const DefaultTTL = 10 * time.Second

// Cache memoizes change counts, which need `git status`.
type Cache struct {
	TTL time.Duration // 0 means DefaultTTL
	mu  sync.Mutex
	m   map[string]entry
}

type entry struct {
	at      time.Time
	changes *int
}

// Changes returns the number of changed files, measured at most once per TTL.
func (c *Cache) Changes(ctx context.Context, root string) *int {
	c.mu.Lock()
	if c.m == nil {
		c.m = map[string]entry{}
	}
	ttl := c.TTL
	if ttl == 0 {
		ttl = DefaultTTL
	}
	if e, ok := c.m[root]; ok && time.Since(e.at) < ttl {
		c.mu.Unlock()
		return e.changes
	}
	c.mu.Unlock()

	changes := count(ctx, root)
	if ctx.Err() != nil {
		return changes // the caller went away: nothing was learned
	}
	c.mu.Lock()
	c.m[root] = entry{at: time.Now(), changes: changes}
	c.mu.Unlock()
	return changes
}

// count runs `git status`, or returns nil when it cannot do so safely.
func count(ctx context.Context, root string) *int {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	// A filter is a program that git runs on file contents. One that the
	// repository itself configures would be the project's own code.
	filters, err := Run(ctx, root, "config", "--show-scope", "--get-regexp", `^filter\..*\.(clean|process)$`)
	var exit *exec.ExitError
	if err != nil && (!errors.As(err, &exit) || exit.ExitCode() != 1) { // 1: no such setting
		return nil
	}
	for _, line := range strings.Split(string(filters), "\n") {
		// The user's own filters, such as Git LFS, have the scope "global".
		if strings.HasPrefix(line, "local\t") || strings.HasPrefix(line, "worktree\t") {
			return nil
		}
	}
	// Submodules have their own configuration, so git must not look inside.
	out, err := Run(ctx, root, "status", "--porcelain=v1", "-uall", "--ignore-submodules=dirty")
	if err != nil {
		return nil
	}
	n := bytes.Count(out, []byte{'\n'})
	return &n
}

// Run runs a git command that only reads. A repository's configuration can
// name programs for git to start; Run switches those off, because Forge
// reads projects the user may only have downloaded.
func Run(ctx context.Context, root string, args ...string) ([]byte, error) {
	// --no-optional-locks: never take git's index lock, so Forge cannot
	// interfere with git commands the user is running.
	cmd := exec.CommandContext(ctx, "git", append([]string{"--no-optional-locks",
		"-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null", "-C", root}, args...)...)
	// Never ask for a password or download objects missing from a partial clone.
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_NO_LAZY_FETCH=1")
	return cmd.Output()
}
