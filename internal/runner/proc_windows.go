//go:build windows

package runner

import (
	"os/exec"
	"syscall"
	"unsafe"
)

const (
	createNoWindow              = 0x08000000
	jobObjectExtendedLimitInfo  = 9
	jobObjectLimitKillOnClose   = 0x00002000
	processSetQuota             = 0x0100
	processTerminate            = 0x0001
)

var (
	kernel32                     = syscall.NewLazyDLL("kernel32.dll")
	procCreateJobObjectW         = kernel32.NewProc("CreateJobObjectW")
	procSetInformationJobObject  = kernel32.NewProc("SetInformationJobObject")
	procAssignProcessToJobObject = kernel32.NewProc("AssignProcessToJobObject")
	procOpenProcess              = kernel32.NewProc("OpenProcess")
)

type jobHandle uintptr

type jobObjectBasicLimitInformation struct {
	PerProcessUserTimeLimit int64
	PerJobUserTimeLimit     int64
	LimitFlags              uint32
	MinimumWorkingSetSize   uintptr
	MaximumWorkingSetSize   uintptr
	ActiveProcessLimit      uint32
	Affinity                uintptr
	PriorityClass           uint32
	SchedulingClass         uint32
}

type ioCounters struct {
	ReadOperationCount  uint64
	WriteOperationCount uint64
	OtherOperationCount uint64
	ReadTransferCount   uint64
	WriteTransferCount  uint64
	OtherTransferCount  uint64
}

type jobObjectExtendedLimitInformation struct {
	BasicLimitInformation jobObjectBasicLimitInformation
	IoInfo                ioCounters
	ProcessMemoryLimit    uintptr
	JobMemoryLimit        uintptr
	PeakProcessMemoryUsed uintptr
	PeakJobMemoryUsed     uintptr
}

// configureCmd hides the child console window on Windows.
func configureCmd(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: createNoWindow,
	}
}

// attachKillOnClose puts the child into a Job Object so it is killed automatically
// when this bridge process exits for any reason (including closing the console window).
func attachKillOnClose(cmd *exec.Cmd) jobHandle {
	if cmd.Process == nil {
		return 0
	}
	h, _, _ := procCreateJobObjectW.Call(0, 0)
	if h == 0 {
		return 0
	}
	var info jobObjectExtendedLimitInformation
	info.BasicLimitInformation.LimitFlags = jobObjectLimitKillOnClose
	ok, _, _ := procSetInformationJobObject.Call(
		h,
		jobObjectExtendedLimitInfo,
		uintptr(unsafe.Pointer(&info)),
		unsafe.Sizeof(info),
	)
	if ok == 0 {
		_ = syscall.CloseHandle(syscall.Handle(h))
		return 0
	}
	ph, _, _ := procOpenProcess.Call(processSetQuota|processTerminate, 0, uintptr(cmd.Process.Pid))
	if ph == 0 {
		_ = syscall.CloseHandle(syscall.Handle(h))
		return 0
	}
	defer syscall.CloseHandle(syscall.Handle(ph))
	ok, _, _ = procAssignProcessToJobObject.Call(h, ph)
	if ok == 0 {
		_ = syscall.CloseHandle(syscall.Handle(h))
		return 0
	}
	return jobHandle(h)
}

func closeJob(h jobHandle) {
	if h != 0 {
		_ = syscall.CloseHandle(syscall.Handle(h))
	}
}
