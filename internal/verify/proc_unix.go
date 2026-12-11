//go:build !windows

package verify

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"syscall"
)

func verifySignals() []os.Signal {
	return []os.Signal{os.Interrupt, syscall.SIGTERM}
}

// configureProcess 统一为 Unix 子进程建独立进程组，便于进程组级降权、超时回收与中断防孤儿。
func configureProcess(cmd *exec.Cmd, _ bool) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// attachProcessGuard 返回终止整棵子进程树的函数与清理函数。
func attachProcessGuard(cmd *exec.Cmd) (terminate func(), cleanup func()) {
	return func() { killProcessTree(cmd) }, func() {}
}

// applyLowPriority 对整棵子进程组应用 POSIX setpriority（+10，无需 root），
// 覆盖 shell 及其已派生/将派生的子进程；受限沙箱被拒绝时打 [INFO] 优雅继续，不污染子进程 stderr。
func applyLowPriority(cmd *exec.Cmd, out io.Writer) {
	if cmd.Process == nil || cmd.Process.Pid <= 0 {
		return
	}
	err := syscall.Setpriority(syscall.PRIO_PGRP, cmd.Process.Pid, 10)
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
