//go:build windows

package verify

import (
	"errors"
	"os"
	"syscall"
	"unsafe"
)

var (
	kernel32DLL      = syscall.NewLazyDLL("kernel32.dll")
	procLockFileEx   = kernel32DLL.NewProc("LockFileEx")
	procUnlockFileEx = kernel32DLL.NewProc("UnlockFileEx")
)

const (
	lockfileFailImmediately = 0x00000001
	lockfileExclusiveLock   = 0x00000002
	errorLockViolation      = syscall.Errno(33)
	// 锁高位字节偏移，使偏移 0 处的持锁者文本元数据在 Windows 上仍可供等待方读取。
	lockRegionOffset = 0x10000
)

func lockFileEx(f *os.File, flags uint32) error {
	ol := syscall.Overlapped{Offset: lockRegionOffset}
	r1, _, err := procLockFileEx.Call(
		f.Fd(),
		uintptr(flags),
		0,
		1,
		0,
		uintptr(unsafe.Pointer(&ol)),
	)
	if r1 == 0 {
		return err
	}
	return nil
}

func tryFileLock(f *os.File) (bool, error) {
	err := lockFileEx(f, lockfileExclusiveLock|lockfileFailImmediately)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, errorLockViolation) {
		return false, nil
	}
	return false, err
}

func lockFileBlocking(f *os.File) error {
	return lockFileEx(f, lockfileExclusiveLock)
}

func unlockFile(f *os.File) error {
	ol := syscall.Overlapped{Offset: lockRegionOffset}
	r1, _, err := procUnlockFileEx.Call(
		f.Fd(),
		0,
		1,
		0,
		uintptr(unsafe.Pointer(&ol)),
	)
	if r1 == 0 {
		return err
	}
	return nil
}
