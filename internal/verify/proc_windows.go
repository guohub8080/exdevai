//go:build windows

package verify

import (
	"io"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"unsafe"
)

var (
	procCreateJobObjectW         = kernel32DLL.NewProc("CreateJobObjectW")
	procSetInformationJobObject  = kernel32DLL.NewProc("SetInformationJobObject")
	procAssignProcessToJobObject = kernel32DLL.NewProc("AssignProcessToJobObject")
	procTerminateJobObject       = kernel32DLL.NewProc("TerminateJobObject")
)

const (
	belowNormalPriorityClass          = 0x00004000
	jobObjectExtendedLimitInformation = 9
	jobObjectLimitKillOnJobClose      = 0x00002000
	processSetQuota                   = 0x0100
	processTerminate                  = 0x0001
)

type jobObjectBasicLimitInfo struct {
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

type jobObjectExtendedLimitInfo struct {
	BasicLimitInformation jobObjectBasicLimitInfo
	IoInfo                [6]uint64
	ProcessMemoryLimit    uintptr
	JobMemoryLimit        uintptr
	PeakProcessMemoryUsed uintptr
	PeakJobMemoryUsed     uintptr
}

func verifySignals() []os.Signal {
	return []os.Signal{os.Interrupt, syscall.SIGTERM}
}

// configureProcess 在 Windows 上为低优先级步骤设置 BELOW_NORMAL_PRIORITY_CLASS。
func configureProcess(cmd *exec.Cmd, lowPriority bool) {
	if lowPriority {
		cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: belowNormalPriorityClass}
	}
}

// attachProcessGuard 优先为子进程绑定带 KILL_ON_JOB_CLOSE 的 Win32 Job Object，
// 防止父进程异常终止后留下孤儿编译进程；受限环境绑定失败时优雅回退 taskkill 兜底。
func attachProcessGuard(cmd *exec.Cmd) (terminate func(), cleanup func()) {
	job := bindKillOnCloseJob(cmd)
	terminate = func() {
		if job != 0 {
			_, _, _ = procTerminateJobObject.Call(uintptr(job), 1)
		}
		killProcessTree(cmd)
	}
	cleanup = func() {
		if job != 0 {
			_ = syscall.CloseHandle(job)
		}
	}
	return terminate, cleanup
}

func bindKillOnCloseJob(cmd *exec.Cmd) syscall.Handle {
	if cmd.Process == nil || cmd.Process.Pid <= 0 {
		return 0
	}
	r1, _, _ := procCreateJobObjectW.Call(0, 0)
	if r1 == 0 {
		return 0
	}
	job := syscall.Handle(r1)
	info := jobObjectExtendedLimitInfo{
		BasicLimitInformation: jobObjectBasicLimitInfo{
			LimitFlags: jobObjectLimitKillOnJobClose,
		},
	}
	ok, _, _ := procSetInformationJobObject.Call(
		uintptr(job),
		jobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		unsafe.Sizeof(info),
	)
	if ok == 0 {
		_ = syscall.CloseHandle(job)
		return 0
	}
	proc, err := syscall.OpenProcess(processSetQuota|processTerminate, false, uint32(cmd.Process.Pid))
	if err != nil {
		_ = syscall.CloseHandle(job)
		return 0
	}
	defer func() { _ = syscall.CloseHandle(proc) }()
	assigned, _, _ := procAssignProcessToJobObject.Call(uintptr(job), uintptr(proc))
	if assigned == 0 {
		_ = syscall.CloseHandle(job)
		return 0
	}
	return job
}

// applyLowPriority 在 Windows 上已于进程创建时通过 CreationFlags 生效，此处无需额外操作。
func applyLowPriority(_ *exec.Cmd, _ io.Writer) {}

// killProcessTree 在 Windows 上优先用 taskkill /T /F 终止整棵子进程树，失败时回退 Process.Kill。
func killProcessTree(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	pid := cmd.Process.Pid
	if pid > 0 {
		_ = exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(pid)).Run()
	}
	_ = cmd.Process.Kill()
}
