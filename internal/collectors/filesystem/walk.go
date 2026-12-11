package filesystem

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/mranandkumarsharma/forge/internal/domain"
)

// WalkLimits bound a directory measurement.
type WalkLimits struct {
	MaxEntries int           // stop after this many entries
	Budget     time.Duration // stop after this much time
}

// DefaultWalkLimits keeps a single directory measurement cheap.
var DefaultWalkLimits = WalkLimits{MaxEntries: 1_000_000, Budget: 10 * time.Second}

var errStop = errors.New("stop")

// Measure walks root and sums allocated disk blocks. It never follows
// symlinks, never crosses into another filesystem, and counts each hard-linked
// inode once. Hitting a limit yields a partial result (Complete=false), not
// an error. Only a missing or unreadable root is an error.
func Measure(ctx context.Context, root string, lim WalkLimits) (domain.DirUsage, error) {
	u := domain.DirUsage{Path: root, Complete: true}
	rootInfo, err := os.Lstat(root)
	if err != nil {
		return u, err
	}
	rootStat, ok := rootInfo.Sys().(*syscall.Stat_t)
	if !ok || !rootInfo.IsDir() {
		return u, fmt.Errorf("%s is not a directory", root)
	}
	type inode struct {
		dev int32
		ino uint64
	}
	seen := map[inode]bool{}
	deadline := time.Now().Add(lim.Budget)
	entries := 0

	stop := func(reason string) error {
		u.Complete = false
		u.StopReason = reason
		return errStop
	}

	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			u.Unreadable++
			u.Complete = false
			if d != nil && d.IsDir() && path != root {
				return fs.SkipDir
			}
			if path == root {
				return err
			}
			return nil
		}
		entries++
		if entries%1024 == 0 {
			if ctx.Err() != nil {
				return stop("cancelled")
			}
			if time.Now().After(deadline) {
				return stop(fmt.Sprintf("time budget %v exceeded", lim.Budget))
			}
		}
		if entries > lim.MaxEntries {
			return stop(fmt.Sprintf("entry limit %d reached", lim.MaxEntries))
		}
		info, err := d.Info()
		if err != nil {
			u.Unreadable++ // vanished or unreadable mid-walk
			return nil
		}
		st, ok := info.Sys().(*syscall.Stat_t)
		if !ok {
			return nil
		}
		if d.IsDir() && path != root && st.Dev != rootStat.Dev {
			return fs.SkipDir // another filesystem mounted inside
		}
		if st.Nlink > 1 && !d.IsDir() {
			k := inode{st.Dev, st.Ino}
			if seen[k] {
				return nil
			}
			seen[k] = true
		}
		u.AllocatedBytes += uint64(st.Blocks) * 512 // st_blocks is in 512-byte units
		if d.Type().IsRegular() {
			u.Files++
		}
		return nil
	})
	if err != nil && !errors.Is(err, errStop) {
		return u, err
	}
	return u, nil
}

// MeasureAll measures each directory. A missing directory is a warning, not
// a failure of the whole collector.
func MeasureAll(ctx context.Context, dirs []string, lim WalkLimits) ([]domain.DirUsage, []domain.Warning, error) {
	var out []domain.DirUsage
	var warns []domain.Warning
	for _, d := range dirs {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		u, err := Measure(ctx, d, lim)
		if err != nil {
			kind := domain.WarnUnavailable
			if errors.Is(err, fs.ErrPermission) {
				kind = domain.WarnPermissionDenied
			}
			warns = append(warns, domain.Warning{Kind: kind, Message: fmt.Sprintf("cannot measure %s: %v", d, err)})
			continue
		}
		if !u.Complete {
			msg := fmt.Sprintf("%s: size is a lower bound", d)
			if u.StopReason != "" {
				msg += " (" + u.StopReason + ")"
			}
			if u.Unreadable > 0 {
				msg += fmt.Sprintf(" (%d entries unreadable)", u.Unreadable)
			}
			warns = append(warns, domain.Warning{Kind: domain.WarnPermissionDenied, Message: msg})
		}
		out = append(out, u)
	}
	return out, warns, nil
}
