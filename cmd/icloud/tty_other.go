//go:build !linux && !darwin && !windows

package main

import (
	"github.com/s8a-uk/icloud-cli/internal/apperr"
	"github.com/s8a-uk/icloud-cli/internal/config"
)

func isTerminal(uintptr) bool {
	return false
}

func readPassword(string) (config.Secret, error) {
	return config.Secret{}, apperr.Usage("no_tty", "interactive password prompt is not supported on this platform")
}
