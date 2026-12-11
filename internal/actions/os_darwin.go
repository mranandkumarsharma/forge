//go:build darwin

package actions

import (
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

// SystemOS is the real process interface.
type SystemOS struct{}

func (SystemOS) Identity(pid int) (int64, int, string, error) {
	kp, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		return 0, 0, "", err
	}
	if kp.Proc.P_pid != int32(pid) {
		return 0, 0, "", syscall.ESRCH // the kernel returns an empty record for missing PIDs
	}
	st := kp.Proc.P_starttime
	return st.Sec*1000 + int64(st.Usec)/1000, int(kp.Eproc.Ucred.Uid), unix.ByteSliceToString(kp.Proc.P_comm[:]), nil
}

func (SystemOS) Signal(pid int, sig syscall.Signal) error { return syscall.Kill(pid, sig) }

func (SystemOS) Self() (int, int, int) { return os.Getpid(), os.Getppid(), os.Getuid() }
