//go:build darwin && cgo

// Package layoutcheck reports C struct layouts from the macOS SDK headers so
// tests can verify the hand-written layouts in package macos. It is imported
// only by tests; the forge binary never links it.
package layoutcheck

/*
#include <libproc.h>
#include <sys/proc_info.h>
#include <sys/param.h>
*/
import "C"

import "unsafe"

// Layout holds sizes, offsets, and constants as compiled from the SDK.
type Layout struct {
	SizeofTaskInfo, OffsetResident, OffsetTotalUser, OffsetTotalSystem        uintptr
	SizeofVnodePathInfo, OffsetCdirPath                                       uintptr
	ProcPIDTaskInfo, ProcPIDVnodePathInfo, ProcPIDPathInfoMaxSize, MaxPathLen int
}

// Get returns the SDK layout.
func Get() Layout {
	var ti C.struct_proc_taskinfo
	var vp C.struct_proc_vnodepathinfo
	return Layout{
		SizeofTaskInfo:         unsafe.Sizeof(ti),
		OffsetResident:         unsafe.Offsetof(ti.pti_resident_size),
		OffsetTotalUser:        unsafe.Offsetof(ti.pti_total_user),
		OffsetTotalSystem:      unsafe.Offsetof(ti.pti_total_system),
		SizeofVnodePathInfo:    unsafe.Sizeof(vp),
		OffsetCdirPath:         unsafe.Offsetof(vp.pvi_cdir) + unsafe.Offsetof(vp.pvi_cdir.vip_path),
		ProcPIDTaskInfo:        int(C.PROC_PIDTASKINFO),
		ProcPIDVnodePathInfo:   int(C.PROC_PIDVNODEPATHINFO),
		ProcPIDPathInfoMaxSize: int(C.PROC_PIDPATHINFO_MAXSIZE),
		MaxPathLen:             int(C.MAXPATHLEN),
	}
}
