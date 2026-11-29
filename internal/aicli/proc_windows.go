//go:build windows

package aicli

import (
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"unsafe"
)

// createNoWindow starts a console program without a console window: the
// app is a GUI one.
const createNoWindow = 0x08000000

func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
}

var (
	kernel32                     = syscall.NewLazyDLL("kernel32.dll")
	procCreateJobObjectW         = kernel32.NewProc("CreateJobObjectW")
	procSetInformationJobObject  = kernel32.NewProc("SetInformationJobObject")
	procAssignProcessToJobObject = kernel32.NewProc("AssignProcessToJobObject")
	procTerminateJobObject       = kernel32.NewProc("TerminateJobObject")
)

const (
	jobObjectExtendedLimitInformation = 9
	jobObjectLimitKillOnJobClose      = 0x2000
	processSetQuota                   = 0x0100
	processTerminate                  = 0x0001
)

type ioCounters struct {
	ReadOperationCount, WriteOperationCount, OtherOperationCount uint64
	ReadTransferCount, WriteTransferCount, OtherTransferCount    uint64
}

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

type jobObjectExtendedLimitInformationT struct {
	BasicLimitInformation jobObjectBasicLimitInformation
	IoInfo                ioCounters
	ProcessMemoryLimit    uintptr
	JobMemoryLimit        uintptr
	PeakProcessMemoryUsed uintptr
	PeakJobMemoryUsed     uintptr
}

// processTree is the process a session started and all it starts: a job
// object holds them, which kills them all at once, and does when the app
// itself ends.
type processTree struct {
	pid int
	job syscall.Handle // 0 when there is none: taskkill /T then
}

func newProcessTree(p *os.Process) *processTree {
	t := &processTree{pid: p.Pid}
	job, _, _ := procCreateJobObjectW.Call(0, 0)
	if job == 0 {
		return t
	}
	var info jobObjectExtendedLimitInformationT
	info.BasicLimitInformation.LimitFlags = jobObjectLimitKillOnJobClose
	ok, _, _ := procSetInformationJobObject.Call(job, jobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), unsafe.Sizeof(info))
	if ok == 0 {
		syscall.CloseHandle(syscall.Handle(job))
		return t
	}
	h, err := syscall.OpenProcess(processSetQuota|processTerminate, false, uint32(p.Pid))
	if err != nil {
		syscall.CloseHandle(syscall.Handle(job))
		return t
	}
	defer syscall.CloseHandle(h)
	if ok, _, _ := procAssignProcessToJobObject.Call(job, uintptr(h)); ok == 0 {
		syscall.CloseHandle(syscall.Handle(job))
		return t
	}
	t.job = syscall.Handle(job)
	return t
}

// kill ends the process and those it started.
func (t *processTree) kill() {
	if t.job != 0 {
		procTerminateJobObject.Call(uintptr(t.job), 1)
		return
	}
	// The tree of the PID this session started, never programs by name.
	cmd := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(t.pid))
	hideWindow(cmd)
	cmd.Run()
}

// release lets go of the job, ending what is left of it.
func (t *processTree) release() {
	if t.job != 0 {
		syscall.CloseHandle(t.job)
		t.job = 0
	}
}
