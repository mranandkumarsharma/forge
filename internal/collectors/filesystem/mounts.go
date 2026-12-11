// Package filesystem reports mounted volumes and measures configured
// directories.
package filesystem

import (
	"github.com/mranandkumarsharma/forge/internal/domain"
)

// MountsName and DirsName are the collectors' stable names.
const (
	MountsName = "filesystems"
	DirsName   = "directories"
)

// mount is a raw mount table entry.
type mount struct {
	domain.Filesystem
	NoBrowse bool
}

// alwaysShown are hidden (nobrowse) mounts that still matter to developers:
// the sealed system volume and the volume holding user data.
var alwaysShown = map[string]bool{"/": true, "/System/Volumes/Data": true}

var skipTypes = map[string]bool{"devfs": true, "autofs": true, "nullfs": true}

// selectMounts keeps user-relevant volumes: the system and data volumes plus
// any browsable, non-pseudo filesystem (external disks, disk images).
func selectMounts(ms []mount) []domain.Filesystem {
	var out []domain.Filesystem
	for _, m := range ms {
		if skipTypes[m.Type] || m.TotalBytes == 0 {
			continue
		}
		if m.NoBrowse && !alwaysShown[m.MountPoint] {
			continue
		}
		out = append(out, m.Filesystem)
	}
	return out
}
