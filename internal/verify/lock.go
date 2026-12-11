package verify

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// LocksDirEnv 是自定义资源锁目录的环境变量名（缺省为 ~/.exdevai/locks）。
const LocksDirEnv = "EXDEVAI_LOCKS_DIR"

// resolveLocksDir 解析资源锁目录：EXDEVAI_LOCKS_DIR 优先，否则 ~/.exdevai/locks。
func resolveLocksDir() (string, error) {
	if env := strings.TrimSpace(os.Getenv(LocksDirEnv)); env != "" {
		return env, nil
	}
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return "", fmt.Errorf("无法定位用户主目录以创建资源锁（可设置 %s）: %w", LocksDirEnv, err)
	}
	return filepath.Join(home, ".exdevai", "locks"), nil
}

// acquireLock 获取跨进程内核排他锁；返回 (释放函数, 退出码, 环境错误)。
//
// 进程异常崩溃时由 OS 内核自动释放，无残留死锁。
// 等待期间响应 ctx 取消（返回 code=1）与 lockTimeout 超时（返回 code=TimeoutExitCode=124）。
func acquireLock(ctx context.Context, lockTimeout time.Duration, name, target, root string, out, errW io.Writer) (func(), int, error) {
	dir, err := resolveLocksDir()
	if err != nil {
		return nil, 2, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, 2, fmt.Errorf("创建资源锁目录失败（如受沙箱限制可设置环境变量 %s 指定可写锁目录）: %w", LocksDirEnv, err)
	}
	path := filepath.Join(dir, name+".lock")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, 2, fmt.Errorf("打开资源锁 %s 失败（可设置 %s 覆盖目录）: %w", path, LocksDirEnv, err)
	}
	ok, err := tryFileLock(f)
	if err != nil {
		_ = f.Close()
		return nil, 2, fmt.Errorf("尝试获取资源锁 %s 失败: %w", name, err)
	}
	if !ok {
		if holder := readLockHolder(path); holder != "" {
			fmt.Fprintf(out, "[INFO] 等待资源锁 %s（已被 %s 占用）...\n", name, holder)
		} else {
			fmt.Fprintf(out, "[INFO] 等待资源锁 %s...\n", name)
		}
		waitCtx := ctx
		var cancel context.CancelFunc
		if lockTimeout > 0 {
			waitCtx, cancel = context.WithTimeout(ctx, lockTimeout)
			defer cancel()
		}
		backoff := 25 * time.Millisecond
		for !ok {
			timer := time.NewTimer(backoff)
			select {
			case <-waitCtx.Done():
				timer.Stop()
				_ = f.Close()
				if ctx.Err() != nil {
					fmt.Fprintf(errW, "[FAIL] 等待资源锁 %s 被信号中断\n", name)
					return nil, 1, nil
				}
				if lockTimeout > 0 && errors.Is(waitCtx.Err(), context.DeadlineExceeded) {
					if holder := readLockHolder(path); holder != "" {
						fmt.Fprintf(errW, "[FAIL] 等待资源锁 %s 超时（limit=%s，当前持有者: %s）\n", name, lockTimeout, holder)
					} else {
						fmt.Fprintf(errW, "[FAIL] 等待资源锁 %s 超时（limit=%s）\n", name, lockTimeout)
					}
					return nil, TimeoutExitCode, nil
				}
				fmt.Fprintf(errW, "[FAIL] 等待资源锁 %s 被中断\n", name)
				return nil, 1, nil
			case <-timer.C:
			}
			ok, err = tryFileLock(f)
			if err != nil {
				_ = f.Close()
				return nil, 2, fmt.Errorf("等待资源锁 %s 失败: %w", name, err)
			}
			if backoff < 200*time.Millisecond {
				backoff *= 2
				if backoff > 200*time.Millisecond {
					backoff = 200 * time.Millisecond
				}
			}
		}
	}
	writeLockHolder(f, target, root)
	fmt.Fprintf(out, "[INFO] 已获取资源锁 %s\n", name)
	return func() {
		_ = unlockFile(f)
		_ = f.Close()
	}, 0, nil
}

func readLockHolder(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

func writeLockHolder(f *os.File, target, root string) {
	info := fmt.Sprintf("pid=%d target=%s root=%s\n", os.Getpid(), target, filepath.ToSlash(root))
	_ = f.Truncate(0)
	_, _ = f.Seek(0, io.SeekStart)
	_, _ = f.WriteString(info)
	_ = f.Sync()
}
