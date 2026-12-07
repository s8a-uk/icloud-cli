package commands

import (
	"context"
	"strconv"

	"github.com/s8a-uk/icloud-cli/internal/apperr"
	"github.com/s8a-uk/icloud-cli/internal/cli"
	"github.com/s8a-uk/icloud-cli/internal/output"
)

func newMailCommand() *cli.Command {
	return &cli.Command{
		Name:    "mail",
		Summary: "Read-only iCloud Mail folders and messages (requires an @icloud.com address)",
		Subcommands: []*cli.Command{
			newMailFoldersCommand(),
			newMailListCommand(),
			newMailGetCommand(),
		},
	}
}

func newMailFoldersCommand() *cli.Command {
	return &cli.Command{
		Name:    "folders",
		Summary: "List iCloud Mail folders",
		Fields:  []string{"id", "name", "message_count"},
		Run: func(ctx context.Context, inv *cli.Invocation) (*output.Result, error) {
			svc, account, err := getRuntime(inv).resolveService(inv)
			if err != nil {
				return nil, err
			}
			folders, err := svc.MailFolders(ctx, account)
			if err != nil {
				return nil, err
			}
			return &output.Result{Data: folders, Columns: inv.Command.Fields}, nil
		},
	}
}

func newMailListCommand() *cli.Command {
	return &cli.Command{
		Name:    "list",
		Summary: "List messages in an iCloud Mail folder",
		Flags: []cli.Flag{
			{Name: "folder", Type: cli.FlagString, Default: "INBOX", Description: "Folder ID or name"},
			{Name: "limit", Type: cli.FlagString, Default: "25", Description: "Maximum number of messages to return"},
		},
		Fields: []string{"id", "date", "from", "subject"},
		Run: func(ctx context.Context, inv *cli.Invocation) (*output.Result, error) {
			limit, err := strconv.Atoi(inv.String("limit"))
			if err != nil || limit <= 0 {
				return nil, apperr.Usage("invalid_limit", "--limit must be a positive integer")
			}
			svc, account, err := getRuntime(inv).resolveService(inv)
			if err != nil {
				return nil, err
			}
			msgs, err := svc.MailList(ctx, account, inv.String("folder"), limit)
			if err != nil {
				return nil, err
			}
			return &output.Result{Data: msgs, Columns: inv.Command.Fields}, nil
		},
	}
}

func newMailGetCommand() *cli.Command {
	return &cli.Command{
		Name:    "get",
		Summary: "Fetch a message's headers and text body by ID (does not mark it read)",
		Args: []cli.Arg{
			{Name: "id", Required: true, Description: "Message ID (from mail list)"},
		},
		Flags: []cli.Flag{
			{Name: "folder", Type: cli.FlagString, Default: "INBOX", Description: "Folder ID or name that holds the message"},
		},
		Run: func(ctx context.Context, inv *cli.Invocation) (*output.Result, error) {
			svc, account, err := getRuntime(inv).resolveService(inv)
			if err != nil {
				return nil, err
			}
			msg, err := svc.MailGet(ctx, account, inv.String("folder"), inv.Args[0])
			if err != nil {
				return nil, err
			}
			return &output.Result{Data: msg}, nil
		},
	}
}
