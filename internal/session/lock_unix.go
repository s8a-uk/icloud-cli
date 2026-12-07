//go:build !windows

package session

import (
	"errors"
	"os"
	"syscall"
	"time"

	"github.com/s8a-uk/icloud-cli/internal/apperr"
)

func acquireLock(f *os.File, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EAGAIN) {
			return apperr.Integrity("lock_failed", "failed to acquire session lock", err)
		}
		if time.Now().After(deadline) {
			return apperr.Integrity("lock_timeout", "timed out waiting for session lock", err)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func releaseLock(f *os.File) {
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
}
