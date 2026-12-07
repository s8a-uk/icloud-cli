package commands

import (
	"time"

	"github.com/s8a-uk/icloud-cli/internal/cli"
	"github.com/s8a-uk/icloud-cli/internal/icloud/auth"
)

func authLoginOpts(inv *cli.Invocation) auth.LoginOptions {
	return auth.LoginOptions{
		Force: inv.Bool("force"),
	}
}

func authLoginNoForce() auth.LoginOptions {
	return auth.LoginOptions{Force: false}
}

func authRenewOpts(within time.Duration, inv *cli.Invocation) auth.RenewOptions {
	return auth.RenewOptions{
		Within:       within,
		Force:        inv.Bool("force"),
		ValidateOnly: inv.Bool("validate-only"),
	}
}
