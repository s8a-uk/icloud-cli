package commands

import (
	"context"

	"github.com/s8a-uk/icloud-cli/internal/cli"
	"github.com/s8a-uk/icloud-cli/internal/output"
)

func newInvitesCommand() *cli.Command {
	return &cli.Command{
		Name:    "invites",
		Summary: "Browse iCloud Invites events via CloudKit",
		Subcommands: []*cli.Command{
			newInvitesListCommand(),
		},
	}
}

func newInvitesListCommand() *cli.Command {
	return &cli.Command{
		Name:    "list",
		Summary: "List iCloud Invites events",
		Fields:  []string{"event_id", "title", "owner"},
		Run: func(ctx context.Context, inv *cli.Invocation) (*output.Result, error) {
			svc, account, err := getRuntime(inv).resolveService(inv)
			if err != nil {
				return nil, err
			}
			list, err := svc.InvitesList(ctx, account)
			if err != nil {
				return nil, err
			}
			return &output.Result{Data: list, Columns: inv.Command.Fields}, nil
		},
	}
}
