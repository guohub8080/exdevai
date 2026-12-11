//go:build !windows

package verify

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/guohub8080/exdevai/internal/gitutil/gitutiltest"
)

// TestVerifySignalKillsGrandchildBeforeUnlock 验证中断信号（SIGINT/SIGTERM）到来时，
// verify 会先杀掉整棵子进程组（含后台派生的孙进程）并回收干净，再释放资源锁，不留孤儿进程。
func TestVerifySignalKillsGrandchildBeforeUnlock(t *testing.T) {
	locksDir := t.TempDir()
	t.Setenv(LocksDirEnv, locksDir)
	repo := gitutiltest.NewRepo(t)
	repo.Write(t, "a.txt", "a\n")
	repo.Commit(t, "init", "a.txt")

	pidFile := filepath.Join(repo.Root, "grandchild.pid")
	cfg := mustConfig(t, `
[verify.rust]
lock = "signal-test"
low_priority = true
steps = [
  { cmd = "sleep 30 & echo $! > grandchild.pid; wait" },
]
`)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var out, errBuf bytes.Buffer
	done := make(chan struct{})
	var code int
	var runErr error
	go func() {
		defer close(done)
		code, runErr = runWithContext(ctx, repo.Root, cfg, "rust", runtime.GOOS, nil, &out, &errBuf)
	}()

	// 等待孙进程启动并落盘 PID
	var childPID int
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(pidFile); err == nil {
			if p, perr := strconv.Atoi(strings.TrimSpace(string(data))); perr == nil && p > 0 {
				childPID = p
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if childPID == 0 {
		cancel()
		<-done
		t.Fatalf("未观测到孙进程写入 PID\nout:\n%s\nerr:\n%s", out.String(), errBuf.String())
	}

	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("取消信号后 verify 未及时退出")
	}
	if runErr != nil || code != 1 {
		t.Fatalf("信号中断应返回 (1, nil)，实际 (%d, %v)\nout:\n%s\nerr:\n%s", code, runErr, out.String(), errBuf.String())
	}
	if !strings.Contains(errBuf.String(), "==> [1] rc=signal FAILED (") {
		t.Errorf("stderr 应含 rc=signal FAILED:\n%s", errBuf.String())
	}

	// 确认孙进程已被彻底终止（短等内核回收）
	dead := false
	for i := 0; i < 40; i++ {
		if err := syscall.Kill(childPID, 0); errors.Is(err, syscall.ESRCH) {
			dead = true
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !dead {
		_ = syscall.Kill(childPID, syscall.SIGKILL)
		t.Fatalf("verify 退出后孙进程 %d 仍存活（孤儿泄漏）", childPID)
	}

	// 确认锁已释放且立即可再次获取
	var o2, e2 bytes.Buffer
	unlock, lcode, err := acquireLock(context.Background(), 100*time.Millisecond, "signal-test", "next", repo.Root, &o2, &e2)
	if err != nil || lcode != 0 {
		t.Fatalf("中断回收后锁应立即可用: (%d, %v)\n%s", lcode, err, e2.String())
	}
	unlock()
}
