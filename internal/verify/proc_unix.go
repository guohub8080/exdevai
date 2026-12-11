//go:build !windows

package verify

import (
	"errors"
	"fmt"
	"io"
	"os/exec"
	"syscall"
)

// configureProcess 设置 Unix 子进程属性：需要超时回收时建独立进程组便于整棵树强杀。
func configureProcess(cmd *exec.Cmd, _, needGroup bool) {
	if needGroup {
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	}
}

// applyLowPriority 在子进程启动后用 POSIX setpriority 降低优先级（+10，无需 root，子进程继承）。
// 若处于受限沙箱/容器被内核拒绝（EPERM/EACCES），打印 [INFO] 提示后优雅继续，不污染子进程 stderr。
func applyLowPriority(cmd *exec.Cmd, out io.Writer) {
	if cmd.Process == nil || cmd.Process.Pid <= 0 {
		return
	}
	err := syscall.Setpriority(syscall.PRIO_PROCESS, cmd.Process.Pid, 10)
	if err == nil || errors.Is(err, syscall.ESRCH) {
		return
	}
	fmt.Fprintf(out, "[INFO] 当前环境不允许调整子进程优先级（%v），已按默认优先级执行\n", err)
}

// killProcessTree 终止子进程及其派生的整棵进程组。
func killProcessTree(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	pid := cmd.Process.Pid
	if pid > 0 {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
	}
	_ = cmd.Process.Kill()
}
