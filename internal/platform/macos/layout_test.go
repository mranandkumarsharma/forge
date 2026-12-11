//go:build darwin && cgo

package macos

import (
	"testing"

	"github.com/mranandkumarsharma/forge/internal/platform/macos/layoutcheck"
)

// TestLayoutMatchesSDK verifies the hand-written struct layouts against the
// SDK headers. Runs whenever cgo is available (the default with Xcode tools).
func TestLayoutMatchesSDK(t *testing.T) {
	sdk := layoutcheck.Get()
	checks := []struct {
		name      string
		ours, sdk int
	}{
		{"sizeof proc_taskinfo", SizeofTaskInfo, int(sdk.SizeofTaskInfo)},
		{"offset pti_resident_size", 8, int(sdk.OffsetResident)},
		{"offset pti_total_user", 16, int(sdk.OffsetTotalUser)},
		{"offset pti_total_system", 24, int(sdk.OffsetTotalSystem)},
		{"sizeof proc_vnodepathinfo", SizeofVnodePathInfo, int(sdk.SizeofVnodePathInfo)},
		{"offset pvi_cdir.vip_path", OffsetCdirPath, int(sdk.OffsetCdirPath)},
		{"MAXPATHLEN", MaxPathLen, sdk.MaxPathLen},
		{"HOST_CPU_LOAD_INFO_COUNT", hostCPULoadInfoCount, sdk.HostCPULoadInfoCount},
		{"PROC_PIDTASKINFO", procPIDTaskInfo, sdk.ProcPIDTaskInfo},
		{"PROC_PIDVNODEPATHINFO", procPIDVnodePathInfo, sdk.ProcPIDVnodePathInfo},
		{"HOST_CPU_LOAD_INFO", hostCPULoadInfo, sdk.HostCPULoadInfo},
		{"PROC_PIDPATHINFO_MAXSIZE", procPIDPathInfoMaxSize, sdk.ProcPIDPathInfoMaxSize},
	}
	for _, c := range checks {
		if c.ours != c.sdk {
			t.Errorf("%s: ours %d, SDK %d", c.name, c.ours, c.sdk)
		}
	}
}
