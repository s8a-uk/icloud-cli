//go:build !windows

package config

import (
	"fmt"
	"os"

	"github.com/s8a-uk/icloud-cli/internal/apperr"
)

// CheckPrivateFilePerm verifies that a secret file is not readable or writable by group/others.
func CheckPrivateFilePerm(path string) error {
	fi, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return apperr.Internal(err)
	}
	mode := fi.Mode().Perm()
	if mode&0o077 != 0 {
		return apperr.Integrity(
			"insecure_permissions",
			fmt.Sprintf("file %s has overly permissive mode %04o (expected 0600)", path, mode),
			nil,
		).WithHint(fmt.Sprintf("run: chmod 600 %s", path))
	}
	return nil
}
