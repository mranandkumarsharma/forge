//go:build darwin

// Package macos binds the few libproc and mach functions Forge needs, using
// purego so Forge builds without cgo. Struct layouts are hand-written and
// verified against the system headers by layout_test.go.
package macos

import (
	"encoding/binary"
	"fmt"
	"runtime"
	"sync"
	"syscall"
	"unsafe"

	"github.com/ebitengine/purego"
)

const (
	procPIDTaskInfo        = 4 // PROC_PIDTASKINFO
	procPIDVnodePathInfo   = 9 // PROC_PIDVNODEPATHINFO
	hostCPULoadInfo        = 3 // HOST_CPU_LOAD_INFO
	hostCPULoadInfoCount   = 4 // CPU_STATE_MAX natural_t values
	procPIDPathInfoMaxSize = 4 * 1024

	// SizeofTaskInfo is sizeof(struct proc_taskinfo).
	SizeofTaskInfo = 96
	// SizeofVnodePathInfo is sizeof(struct proc_vnodepathinfo).
	SizeofVnodePathInfo = 2352
	// OffsetCdirPath is offsetof(struct proc_vnodepathinfo, pvi_cdir.vip_path).
	OffsetCdirPath = 152
	// MaxPathLen is MAXPATHLEN.
	MaxPathLen = 1024
)

type lib struct {
	procPidinfo      func(pid, flavor int32, arg uint64, buf unsafe.Pointer, size int32) int32
	procPidpath      func(pid int32, buf unsafe.Pointer, size uint32) int32
	errnoPtr         func() *int32
	machTimebaseInfo func(info unsafe.Pointer) int32
	machHostSelf     func() uint32
	hostStatistics   func(host uint32, flavor int32, info unsafe.Pointer, count *uint32) int32
	host             uint32
	timebaseNumer    uint64
	timebaseDenom    uint64
}

var load = sync.OnceValues(func() (*lib, error) {
	h, err := purego.Dlopen("/usr/lib/libSystem.B.dylib", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		return nil, fmt.Errorf("loading libSystem: %w", err)
	}
	l := &lib{}
	reg := func(fn any, name string) (err error) {
		defer func() {
			if r := recover(); r != nil {
				err = fmt.Errorf("binding %s: %v", name, r)
			}
		}()
		purego.RegisterLibFunc(fn, h, name)
		return nil
	}
	for _, b := range []struct {
		fn   any
		name string
	}{
		{&l.procPidinfo, "proc_pidinfo"},
		{&l.procPidpath, "proc_pidpath"},
		{&l.errnoPtr, "__error"},
		{&l.machTimebaseInfo, "mach_timebase_info"},
		{&l.machHostSelf, "mach_host_self"},
		{&l.hostStatistics, "host_statistics"},
	} {
		if err := reg(b.fn, b.name); err != nil {
			return nil, err
		}
	}
	var tb [2]uint32
	if kr := l.machTimebaseInfo(unsafe.Pointer(&tb)); kr != 0 || tb[1] == 0 {
		return nil, fmt.Errorf("mach_timebase_info failed: %d", kr)
	}
	l.timebaseNumer, l.timebaseDenom = uint64(tb[0]), uint64(tb[1])
	// mach_host_self returns a send right; acquire it once per process.
	l.host = l.machHostSelf()
	return l, nil
})

// Available reports whether the bindings loaded.
func Available() error {
	_, err := load()
	return err
}

// pidinfo calls proc_pidinfo and returns errno on failure. The OS thread is
// locked so errno is read from the thread that made the call.
func (l *lib) pidinfo(pid int32, flavor int32, buf []byte) (int32, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	n := l.procPidinfo(pid, flavor, 0, unsafe.Pointer(&buf[0]), int32(len(buf)))
	if n <= 0 {
		return n, syscall.Errno(*l.errnoPtr())
	}
	if int(n) < len(buf) {
		return n, fmt.Errorf("proc_pidinfo flavor %d: short read %d of %d bytes", flavor, n, len(buf))
	}
	return n, nil
}

// TaskInfo is the subset of struct proc_taskinfo Forge uses.
type TaskInfo struct {
	RSSBytes  uint64
	CPUTimeNs uint64 // user + system, converted from mach time units
}

// GetTaskInfo returns resident memory and cumulative CPU time for pid.
// Returns syscall.EPERM for processes owned by other users and
// syscall.ESRCH if the process has exited.
func GetTaskInfo(pid int) (TaskInfo, error) {
	l, err := load()
	if err != nil {
		return TaskInfo{}, err
	}
	var buf [SizeofTaskInfo]byte
	if _, err := l.pidinfo(int32(pid), procPIDTaskInfo, buf[:]); err != nil {
		return TaskInfo{}, err
	}
	le := binary.LittleEndian
	user := le.Uint64(buf[16:24])
	sys := le.Uint64(buf[24:32])
	return TaskInfo{
		RSSBytes:  le.Uint64(buf[8:16]),
		CPUTimeNs: l.machToNanos(user + sys),
	}, nil
}

// machToNanos converts mach absolute time units (ticks on Apple silicon,
// nanoseconds on Intel) to nanoseconds.
func (l *lib) machToNanos(t uint64) uint64 {
	if l.timebaseNumer == l.timebaseDenom {
		return t
	}
	// Split to avoid overflow for long-running processes.
	return t/l.timebaseDenom*l.timebaseNumer + t%l.timebaseDenom*l.timebaseNumer/l.timebaseDenom
}

// Cwd returns the current working directory of pid.
func Cwd(pid int) (string, error) {
	l, err := load()
	if err != nil {
		return "", err
	}
	var buf [SizeofVnodePathInfo]byte
	if _, err := l.pidinfo(int32(pid), procPIDVnodePathInfo, buf[:]); err != nil {
		return "", err
	}
	return cString(buf[OffsetCdirPath : OffsetCdirPath+MaxPathLen]), nil
}

// ExePath returns the executable path of pid.
func ExePath(pid int) (string, error) {
	l, err := load()
	if err != nil {
		return "", err
	}
	var buf [procPIDPathInfoMaxSize]byte
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	n := l.procPidpath(int32(pid), unsafe.Pointer(&buf[0]), uint32(len(buf)))
	if n <= 0 {
		return "", syscall.Errno(*l.errnoPtr())
	}
	return string(buf[:n]), nil
}

// CPUTicks are cumulative host CPU ticks since boot, summed over all CPUs.
type CPUTicks struct {
	User, System, Idle, Nice uint64
}

// Busy returns non-idle ticks.
func (t CPUTicks) Busy() uint64 { return t.User + t.System + t.Nice }

// Total returns all ticks.
func (t CPUTicks) Total() uint64 { return t.Busy() + t.Idle }

// HostCPUTicks returns host_statistics(HOST_CPU_LOAD_INFO).
func HostCPUTicks() (CPUTicks, error) {
	l, err := load()
	if err != nil {
		return CPUTicks{}, err
	}
	var info [hostCPULoadInfoCount]uint32
	count := uint32(hostCPULoadInfoCount)
	if kr := l.hostStatistics(l.host, hostCPULoadInfo, unsafe.Pointer(&info), &count); kr != 0 {
		return CPUTicks{}, fmt.Errorf("host_statistics: kern_return %d", kr)
	}
	// Order: CPU_STATE_USER, CPU_STATE_SYSTEM, CPU_STATE_IDLE, CPU_STATE_NICE.
	return CPUTicks{User: uint64(info[0]), System: uint64(info[1]), Idle: uint64(info[2]), Nice: uint64(info[3])}, nil
}

func cString(b []byte) string {
	for i, c := range b {
		if c == 0 {
			return string(b[:i])
		}
	}
	return string(b)
}
