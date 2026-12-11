//go:build darwin

package filesystem

import (
	"context"
	"fmt"

	"golang.org/x/sys/unix"

	"github.com/mranandkumarsharma/forge/internal/domain"
)

const mntDontBrowse = 0x00100000 // MNT_DONTBROWSE

// Mounts lists user-relevant mounted volumes. MNT_NOWAIT returns cached
// statistics so an unresponsive network mount cannot block collection.
func Mounts(ctx context.Context) ([]domain.Filesystem, []domain.Warning, error) {
	n, err := unix.Getfsstat(nil, unix.MNT_NOWAIT)
	if err != nil {
		return nil, nil, fmt.Errorf("getfsstat: %w", err)
	}
	buf := make([]unix.Statfs_t, n+4) // room for mounts appearing meanwhile
	n, err = unix.Getfsstat(buf, unix.MNT_NOWAIT)
	if err != nil {
		return nil, nil, fmt.Errorf("getfsstat: %w", err)
	}
	ms := make([]mount, 0, n)
	for _, s := range buf[:n] {
		bs := uint64(s.Bsize)
		ms = append(ms, mount{
			Filesystem: domain.Filesystem{
				MountPoint:     unix.ByteSliceToString(s.Mntonname[:]),
				Device:         unix.ByteSliceToString(s.Mntfromname[:]),
				Type:           unix.ByteSliceToString(s.Fstypename[:]),
				ReadOnly:       s.Flags&unix.MNT_RDONLY != 0,
				TotalBytes:     s.Blocks * bs,
				UsedBytes:      (s.Blocks - s.Bfree) * bs,
				AvailableBytes: s.Bavail * bs,
			},
			NoBrowse: s.Flags&mntDontBrowse != 0,
		})
	}
	return selectMounts(ms), nil, nil
}
