//go:build windows

package verify

import (
	"io"
	"os/exec"
	"strconv"
	"syscall"
)

const belowNormalPriorityClass = 0x00004000

// configureProcess 在 Windows 上为低优先级步骤设置 BELOW_NORMAL_PRIORITY_CLASS。
func configureProcess(cmd *exec.Cmd, lowPriority, _ bool) {
	if lowPriority {
		cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: belowNormalPriorityClass}
	}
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
