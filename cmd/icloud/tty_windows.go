//go:build windows

package main

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strings"
	"syscall"
	"unsafe"

	"github.com/s8a-uk/icloud-cli/internal/apperr"
	"github.com/s8a-uk/icloud-cli/internal/config"
)

var (
	modkernel32        = syscall.NewLazyDLL("kernel32.dll")
	procGetConsoleMode = modkernel32.NewProc("GetConsoleMode")
	procSetConsoleMode = modkernel32.NewProc("SetConsoleMode")
)

const enableEchoInput = 0x0004

func isTerminal(fd uintptr) bool {
	var mode uint32
	r1, _, _ := procGetConsoleMode.Call(fd, uintptr(unsafe.Pointer(&mode)))
	return r1 != 0
}

func readPassword(prompt string) (config.Secret, error) {
	fd := os.Stdin.Fd()
	var oldMode uint32
	if r1, _, _ := procGetConsoleMode.Call(fd, uintptr(unsafe.Pointer(&oldMode))); r1 == 0 {
		return config.Secret{}, apperr.Usage("no_tty", "stdin is not a terminal")
	}
	newMode := oldMode &^ enableEchoInput
	if r1, _, err := procSetConsoleMode.Call(fd, uintptr(newMode)); r1 == 0 {
		return config.Secret{}, apperr.Internal(err)
	}
	defer func() {
		_, _, _ = procSetConsoleMode.Call(fd, uintptr(oldMode))
		fmt.Fprintln(os.Stderr)
	}()

	fmt.Fprint(os.Stderr, prompt)
	r := bufio.NewReader(os.Stdin)
	line, err := r.ReadString('\n')
	if err != nil && err != io.EOF {
		return config.Secret{}, apperr.Internal(err)
	}
	val := strings.TrimRight(line, "\r\n")
	if val == "" {
		return config.Secret{}, apperr.Usage("empty_password", "password cannot be empty")
	}
	return config.NewSecret(val), nil
}
