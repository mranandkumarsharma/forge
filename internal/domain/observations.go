package domain

import (
	"fmt"
	"time"
)

// Pointer fields in these types are optional: nil means "not observed"
// (permission, unsupported, or not measured), never zero.

// Host is a machine-level resource summary.
type Host struct {
	OSVersion string `json:"os_version"`
	Arch      string `json:"arch"`
	CPUCount  int    `json:"cpu_count"`
	// CPUPercent is busy time across all CPUs over the sampling interval, 0-100.
	CPUPercent *float64 `json:"cpu_percent"`
	MemTotal   uint64   `json:"mem_total_bytes"`
	// MemAvailable is derived from the kernel's memorystatus level
	// (percentage of memory available before pressure), not a page count.
	MemAvailable *uint64 `json:"mem_available_bytes"`
	// MemPressure is the kernel's vm.memory_pressure indicator.
	MemPressure *int `json:"mem_pressure"`
}

// ProcessKey identifies a process. PIDs are reused; start time disambiguates.
type ProcessKey struct {
	PID       int       `json:"pid"`
	StartTime time.Time `json:"start_time"`
}

func (k ProcessKey) String() string { return fmt.Sprintf("%d@%d", k.PID, k.StartTime.UnixMilli()) }

// Process is one observed process. Command lines are never collected.
type Process struct {
	ProcessKey
	PPID int    `json:"ppid"`
	UID  int    `json:"uid"`
	Name string `json:"name"`
	// Own is true when the process belongs to the user running Forge.
	Own        bool     `json:"own"`
	ExePath    *string  `json:"exe_path"`
	Cwd        *string  `json:"cwd"`
	CPUPercent *float64 `json:"cpu_percent"` // of one CPU; may exceed 100
	RSSBytes   *uint64  `json:"rss_bytes"`
}

// Protocol is a transport protocol.
type Protocol string

const (
	TCP Protocol = "tcp"
	UDP Protocol = "udp"
)

// Listener is a listening TCP socket or a bound, unconnected UDP socket.
type Listener struct {
	Protocol Protocol `json:"protocol"`
	Family   string   `json:"family"`  // ipv4 | ipv6
	Address  string   `json:"address"` // "*" for wildcard
	Port     int      `json:"port"`
	// PID is nil when the owner is not visible to an unprivileged user.
	PID    *int   `json:"pid"`
	Source string `json:"source"` // lsof | netstat
}

// Filesystem is a mounted volume.
type Filesystem struct {
	MountPoint string `json:"mount_point"`
	Device     string `json:"device"`
	Type       string `json:"type"`
	ReadOnly   bool   `json:"read_only"`
	TotalBytes uint64 `json:"total_bytes"`
	// UsedBytes is this volume's allocation. On APFS, volumes share a
	// container, so free space is shared across volumes.
	UsedBytes      uint64 `json:"used_bytes"`
	AvailableBytes uint64 `json:"available_bytes"`
}

// DirUsage is the measured size of a configured directory.
type DirUsage struct {
	Path string `json:"path"`
	// AllocatedBytes counts disk blocks actually allocated, with hard links
	// counted once. It can differ from the sum of file sizes.
	AllocatedBytes uint64 `json:"allocated_bytes"`
	Files          int    `json:"files"`
	// Complete is false if the walk stopped early (timeout, entry limit) or
	// some entries were unreadable; the size is then a lower bound.
	Complete   bool   `json:"complete"`
	Unreadable int    `json:"unreadable"`
	StopReason string `json:"stop_reason,omitempty"`
}
