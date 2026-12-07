//go:build windows

package session

import (
	"os"
	"syscall"
	"time"
	"unsafe"

	"github.com/s8a-uk/icloud-cli/internal/apperr"
)

var (
	modkernel32      = syscall.NewLazyDLL("kernel32.dll")
	procLockFileEx   = modkernel32.NewProc("LockFileEx")
	procUnlockFileEx = modkernel32.NewProc("UnlockFileEx")
)

const (
	lockfileExclusiveLock   = 0x00000002
	lockfileFailImmediately = 0x00000001
)

func acquireLock(f *os.File, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	var ov syscall.Overlapped
	for {
		r1, _, err := procLockFileEx.Call(
			f.Fd(),
			uintptr(lockfileExclusiveLock|lockfileFailImmediately),
			0,
			1,
			0,
			uintptr(unsafe.Pointer(&ov)),
		)
		if r1 != 0 {
			return nil
		}
		if time.Now().After(deadline) {
			return apperr.Integrity("lock_timeout", "timed out waiting for session lock", err)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func releaseLock(f *os.File) {
	var ov syscall.Overlapped
	_, _, _ = procUnlockFileEx.Call(f.Fd(), 0, 1, 0, uintptr(unsafe.Pointer(&ov)))
}
