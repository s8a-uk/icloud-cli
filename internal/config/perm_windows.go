//go:build windows

package config

// CheckPrivateFilePerm is a no-op on Windows where POSIX permission bits do not apply.
func CheckPrivateFilePerm(path string) error {
	return nil
}
