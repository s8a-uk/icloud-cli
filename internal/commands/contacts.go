package commands

import (
	"context"

	"github.com/s8a-uk/icloud-cli/internal/cli"
	"github.com/s8a-uk/icloud-cli/internal/output"
)

func newContactsCommand() *cli.Command {
	return &cli.Command{
		Name:    "contacts",
		Summary: "Inspect and search iCloud Contacts",
		Subcommands: []*cli.Command{
			newContactsListCommand(),
			newContactsSearchCommand(),
			newContactsMeCommand(),
		},
	}
}

func newContactsListCommand() *cli.Command {
	return &cli.Command{
		Name:    "list",
		Summary: "List all iCloud contacts",
		Fields:  []string{"contactId", "firstName", "lastName", "companyName", "birthday"},
		Run: func(ctx context.Context, inv *cli.Invocation) (*output.Result, error) {
			svc, account, err := getRuntime(inv).resolveService(inv)
			if err != nil {
				return nil, err
			}
			list, err := svc.ContactsList(ctx, account)
			if err != nil {
				return nil, err
			}
			return &output.Result{Data: list, Columns: inv.Command.Fields}, nil
		},
	}
}

func newContactsSearchCommand() *cli.Command {
	return &cli.Command{
		Name:    "search",
		Summary: "Search iCloud contacts by name, company, email, phone, or notes",
		Args: []cli.Arg{
			{Name: "query", Required: true, Description: "Case-insensitive search substring"},
		},
		Fields: []string{"contactId", "firstName", "lastName", "companyName", "birthday"},
		Run: func(ctx context.Context, inv *cli.Invocation) (*output.Result, error) {
			svc, account, err := getRuntime(inv).resolveService(inv)
			if err != nil {
				return nil, err
			}
			list, err := svc.ContactsSearch(ctx, account, inv.Args[0])
			if err != nil {
				return nil, err
			}
			return &output.Result{Data: list, Columns: inv.Command.Fields}, nil
		},
	}
}

func newContactsMeCommand() *cli.Command {
	return &cli.Command{
		Name:    "me",
		Summary: "Show the account owner's Me card",
		Run: func(ctx context.Context, inv *cli.Invocation) (*output.Result, error) {
			svc, account, err := getRuntime(inv).resolveService(inv)
			if err != nil {
				return nil, err
			}
			me, err := svc.ContactsMe(ctx, account)
			if err != nil {
				return nil, err
			}
			return &output.Result{Data: me}, nil
		},
	}
}
