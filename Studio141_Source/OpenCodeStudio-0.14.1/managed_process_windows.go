//go:build windows

package main

import (
	"os/exec"
	"syscall"
	"unsafe"
)

var jobKernel = syscall.NewLazyDLL("kernel32.dll")
var createJob = jobKernel.NewProc("CreateJobObjectW")
var setJob = jobKernel.NewProc("SetInformationJobObject")
var assignJob = jobKernel.NewProc("AssignProcessToJobObject")

// JOBOBJECT_EXTENDED_LIMIT_INFORMATION (native pointer-sized layout).
type jobBasicLimit struct {
	PerProcess, PerJob   int64
	Flags                uint32
	MinWS, MaxWS         uintptr
	Active               uint32
	Affinity             uintptr
	Priority, Scheduling uint32
}
type jobExtendedLimit struct {
	Basic                                          jobBasicLimit
	IO                                             [6]uint64
	ProcessMemory, JobMemory, PeakProcess, PeakJob uintptr
}

func prepareManaged(cmd *exec.Cmd) { hideProcess(cmd) }
func attachManaged(cmd *exec.Cmd) (func(), error) {
	h, _, e := createJob.Call(0, 0)
	if h == 0 {
		return nil, e
	}
	closeJob := func() { _ = syscall.CloseHandle(syscall.Handle(h)) }
	info := jobExtendedLimit{}
	info.Basic.Flags = 0x2000 // KILL_ON_JOB_CLOSE
	r, _, e := setJob.Call(h, 9, uintptr(unsafe.Pointer(&info)), unsafe.Sizeof(info))
	if r == 0 {
		closeJob()
		return nil, e
	}
	p, e2 := syscall.OpenProcess(0x0100|0x0001, false, uint32(cmd.Process.Pid))
	if e2 != nil {
		closeJob()
		return nil, e2
	}
	defer syscall.CloseHandle(p)
	r, _, e = assignJob.Call(h, uintptr(p))
	if r == 0 {
		closeJob()
		return nil, e
	}
	return closeJob, nil
}
