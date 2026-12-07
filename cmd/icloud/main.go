package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/s8a-uk/icloud-cli/internal/app"
	"github.com/s8a-uk/icloud-cli/internal/apperr"
)

func main() {
	os.Exit(runMain())
}

func runMain() (code int) {
	defer func() {
		if r := recover(); r != nil {
			fmt.Fprintf(os.Stderr, "panic: %v\n", r)
			code = apperr.ExitInternal
		}
	}()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	return app.Run(ctx, os.Args[1:], app.Options{
		Stdin:        os.Stdin,
		Stdout:       os.Stdout,
		Stderr:       os.Stderr,
		IsTTY:        isTerminal(os.Stdout.Fd()),
		ReadPassword: readPassword,
	})
}
