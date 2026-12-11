//go:build darwin

package process

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"time"

	"golang.org/x/sys/unix"

	"github.com/mranandkumarsharma/forge/internal/platform/macos"
)

const zombie = 5 // SZOMB in <sys/proc.h>

func osSources() sources {
	return sources{
		list: listKernel,
		taskInfo: func(pid int) (usage, error) {
			ti, err := macos.GetTaskInfo(pid)
			return usage{RSSBytes: ti.RSSBytes, CPUTimeNs: ti.CPUTimeNs}, err
		},
		exePath: macos.ExePath,
		cwd:     macos.Cwd,
		ps:      runPS,
		uid:     os.Getuid(),
	}
}

func listKernel() ([]entry, error) {
	kp, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return nil, err
	}
	out := make([]entry, 0, len(kp))
	for i := range kp {
		p := &kp[i]
		if p.Proc.P_pid <= 0 || p.Proc.P_stat == zombie {
			continue // kernel_task has no usable identity; zombies hold no resources
		}
		st := p.Proc.P_starttime
		out = append(out, entry{
			PID:       int(p.Proc.P_pid),
			PPID:      int(p.Eproc.Ppid),
			UID:       int(p.Eproc.Ucred.Uid),
			Comm:      unix.ByteSliceToString(p.Proc.P_comm[:]),
			StartTime: time.Unix(st.Sec, int64(st.Usec)*1000),
		})
	}
	return out, nil
}

func runPS(ctx context.Context) (map[int]psUsage, error) {
	out, err := exec.CommandContext(ctx, "/bin/ps", psArgs...).Output()
	if err != nil {
		return nil, fmt.Errorf("/bin/ps: %w", err)
	}
	rows, _ := parsePS(out)
	if len(rows) == 0 {
		return nil, fmt.Errorf("/bin/ps: no parseable rows")
	}
	return rows, nil
}
