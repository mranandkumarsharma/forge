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

// Project is a directory identified as a development project.
type Project struct {
	Root string `json:"root"`
	// Markers are the files that identified the project, e.g. ".git", "go.mod".
	Markers []string `json:"markers"`
}

// DockerEngine describes the engine behind the active Docker context.
type DockerEngine struct {
	Context    string `json:"context"`
	Endpoint   string `json:"endpoint"`
	Kind       string `json:"kind"` // docker-desktop | colima | other
	Version    string `json:"version"`
	APIVersion string `json:"api_version"`
	OS         string `json:"os"` // engine's reported operating system
}

// PortBinding is a container port published on the host.
type PortBinding struct {
	HostIP        string   `json:"host_ip"`
	HostPort      int      `json:"host_port"`
	ContainerPort int      `json:"container_port"`
	Protocol      Protocol `json:"protocol"`
}

// Mount is a container mount. Source is a host path for bind mounts.
type Mount struct {
	Type        string `json:"type"` // bind | volume | tmpfs
	Source      string `json:"source"`
	Destination string `json:"destination"`
	ReadWrite   bool   `json:"read_write"`
}

// Container is a container's metadata. Environment variables are never read.
type Container struct {
	ID     string `json:"id"` // full ID
	Name   string `json:"name"`
	Image  string `json:"image"`
	State  string `json:"state"`  // running | exited | paused | ...
	Status string `json:"status"` // engine's human-readable status
	// Health is nil when the container defines no health check.
	Health  *string       `json:"health"`
	Ports   []PortBinding `json:"ports"`
	Mounts  []Mount       `json:"mounts"`
	Created time.Time     `json:"created"`
	// Compose labels, when the container belongs to a Compose project.
	ComposeProject    string `json:"compose_project,omitempty"`
	ComposeService    string `json:"compose_service,omitempty"`
	ComposeWorkingDir string `json:"compose_working_dir,omitempty"`
}

// Image is a local image. SizeBytes includes shared layers.
type Image struct {
	ID        string    `json:"id"`
	Tags      []string  `json:"tags"`
	SizeBytes uint64    `json:"size_bytes"`
	Created   time.Time `json:"created"`
}

// Volume is a named volume. Its disk usage is not measured.
type Volume struct {
	Name           string `json:"name"`
	Driver         string `json:"driver"`
	ComposeProject string `json:"compose_project,omitempty"`
}

// Docker is everything observed from one engine.
type Docker struct {
	Engine     DockerEngine `json:"engine"`
	Containers []Container  `json:"containers"`
	Images     []Image      `json:"images"`
	Volumes    []Volume     `json:"volumes"`
}

// HTTPCheck is the result of requesting an expectation's health URL.
type HTTPCheck struct {
	Name      string    `json:"name"`
	URL       string    `json:"url"`
	Status    int       `json:"status,omitempty"` // 0 when no response
	LatencyMS int64     `json:"latency_ms"`
	Error     string    `json:"error,omitempty"`
	At        time.Time `json:"at"`
}

// Healthy reports a 2xx or 3xx response.
func (c HTTPCheck) Healthy() bool { return c.Error == "" && c.Status >= 200 && c.Status < 400 }
