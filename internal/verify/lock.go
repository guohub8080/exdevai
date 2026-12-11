package verify

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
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

// acquireLock 获取跨进程内核排他锁；返回释放函数。进程异常崩溃时由 OS 内核自动释放，无残留死锁。
func acquireLock(name, target, root string, out io.Writer) (func(), error) {
	dir, err := resolveLocksDir()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("创建资源锁目录失败: %w", err)
	}
	path := filepath.Join(dir, name+".lock")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, fmt.Errorf("打开资源锁 %s 失败: %w", path, err)
	}
	ok, err := tryFileLock(f)
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("尝试获取资源锁 %s 失败: %w", name, err)
	}
	if !ok {
		if holder := readLockHolder(path); holder != "" {
			fmt.Fprintf(out, "[INFO] 等待资源锁 %s（已被 %s 占用）...\n", name, holder)
		} else {
			fmt.Fprintf(out, "[INFO] 等待资源锁 %s...\n", name)
		}
		if err := lockFileBlocking(f); err != nil {
			_ = f.Close()
			return nil, fmt.Errorf("等待资源锁 %s 失败: %w", name, err)
		}
	}
	writeLockHolder(f, target, root)
	fmt.Fprintf(out, "[INFO] 已获取资源锁 %s\n", name)
	return func() {
		_ = unlockFile(f)
		_ = f.Close()
	}, nil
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
