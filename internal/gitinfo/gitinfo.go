// Package gitinfo reads a repository's branch and change count, read-only.
package gitinfo

import (
	"bufio"
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Info is a repository's state. Changes is nil when not measured.
type Info struct {
	Branch   string `json:"branch,omitempty"` // empty when not a git repo
	Detached bool   `json:"detached,omitempty"`
	Changes  *int   `json:"changes"` // modified, added, deleted, untracked files
}

// Branch reads the current branch from .git/HEAD without running git.
func Branch(root string) (branch string, detached bool) {
	gitDir := filepath.Join(root, ".git")
	if b, err := os.ReadFile(gitDir); err == nil { // worktree or submodule: "gitdir: <path>"
		if d, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "gitdir: "); ok {
			if !filepath.IsAbs(d) {
				d = filepath.Join(root, d)
			}
			gitDir = d
		}
	}
	head, err := os.ReadFile(filepath.Join(gitDir, "HEAD"))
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

// Cache memoizes change counts, which need `git status`.
type Cache struct {
	TTL time.Duration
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
	if e, ok := c.m[root]; ok && time.Since(e.at) < c.TTL {
		c.mu.Unlock()
		return e.changes
	}
	c.mu.Unlock()

	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	// --no-optional-locks: never take git's index lock, so Forge cannot
	// interfere with git commands the user is running.
	cmd := exec.CommandContext(ctx, "git", "--no-optional-locks", "-C", root, "status", "--porcelain=v1", "-uall")
	out, err := cmd.Output()
	var changes *int
	if err == nil {
		n := 0
		sc := bufio.NewScanner(bytes.NewReader(out))
		for sc.Scan() {
			if sc.Text() != "" {
				n++
			}
		}
		changes = &n
	}
	c.mu.Lock()
	c.m[root] = entry{at: time.Now(), changes: changes}
	c.mu.Unlock()
	return changes
}
