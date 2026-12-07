package commands

import (
	"context"

	"github.com/s8a-uk/icloud-cli/internal/apperr"
	"github.com/s8a-uk/icloud-cli/internal/cli"
	"github.com/s8a-uk/icloud-cli/internal/icloud/auth"
	"github.com/s8a-uk/icloud-cli/internal/icloud/services"
	"github.com/s8a-uk/icloud-cli/internal/output"
)

func newHideMyEmailCommand() *cli.Command {
	return &cli.Command{
		Name:    "hidemyemail",
		Summary: "Manage iCloud+ Hide My Email aliases",
		Subcommands: []*cli.Command{
			newHMEListCommand(),
			newHMEGenerateCommand(),
			newHMEDeactivateCommand(),
			newHMEReactivateCommand(),
			newHMEDeleteCommand(),
		},
	}
}

func newHMEListCommand() *cli.Command {
	return &cli.Command{
		Name:    "list",
		Summary: "List all Hide My Email aliases",
		Fields:  []string{"anonymousId", "hme", "label", "isActive", "note"},
		Run: func(ctx context.Context, inv *cli.Invocation) (*output.Result, error) {
			svc, account, err := getRuntime(inv).resolveService(inv)
			if err != nil {
				return nil, err
			}
			list, err := svc.HMEList(ctx, account)
			if err != nil {
				return nil, err
			}
			return &output.Result{Data: list, Columns: inv.Command.Fields}, nil
		},
	}
}

func newHMEGenerateCommand() *cli.Command {
	return &cli.Command{
		Name:    "generate",
		Summary: "Generate (and optionally reserve) a Hide My Email alias",
		Flags: []cli.Flag{
			{Name: "reserve", Type: cli.FlagBool, Description: "Immediately reserve the generated alias"},
			{Name: "label", Type: cli.FlagString, Description: "Label when reserving the alias"},
			{Name: "note", Type: cli.FlagString, Description: "Optional note when reserving the alias"},
		},
		Fields: []string{"hme", "reserved", "label", "anonymousId"},
		Run: func(ctx context.Context, inv *cli.Invocation) (*output.Result, error) {
			reserve := inv.Bool("reserve")
			label := inv.String("label")
			note := inv.String("note")
			if reserve && label == "" {
				return nil, apperr.Usage("missing_label", "--label is required when --reserve is set")
			}

			var out map[string]any
			err := withSessionLock(ctx, inv, func(client *auth.Client) error {
				svc, err := services.NewHideMyEmailService(client)
				if err != nil {
					return err
				}
				email, err := svc.Generate(ctx)
				if err != nil {
					return err
				}
				out = map[string]any{
					"hme":      email,
					"reserved": false,
				}
				if reserve {
					alias, err := svc.Reserve(ctx, email, label, note)
					if err != nil {
						return err
					}
					out["reserved"] = true
					out["label"] = label
					out["anonymousId"] = alias.AnonymousID
				}
				return nil
			})
			if err != nil {
				return nil, err
			}
			return &output.Result{Data: out, Columns: inv.Command.Fields}, nil
		},
	}
}

func newHMEDeactivateCommand() *cli.Command {
	return &cli.Command{
		Name:    "deactivate",
		Summary: "Deactivate a Hide My Email alias",
		Args: []cli.Arg{
			{Name: "anonymous-id", Required: true, Description: "Alias anonymousId"},
		},
		Fields: []string{"anonymousId", "active"},
		Run: func(ctx context.Context, inv *cli.Invocation) (*output.Result, error) {
			id := inv.Args[0]
			err := withSessionLock(ctx, inv, func(client *auth.Client) error {
				svc, err := services.NewHideMyEmailService(client)
				if err != nil {
					return err
				}
				return svc.Deactivate(ctx, id)
			})
			if err != nil {
				return nil, err
			}
			return &output.Result{Data: map[string]any{"anonymousId": id, "active": false}, Columns: inv.Command.Fields}, nil
		},
	}
}

func newHMEReactivateCommand() *cli.Command {
	return &cli.Command{
		Name:    "reactivate",
		Summary: "Reactivate a Hide My Email alias",
		Args: []cli.Arg{
			{Name: "anonymous-id", Required: true, Description: "Alias anonymousId"},
		},
		Fields: []string{"anonymousId", "active"},
		Run: func(ctx context.Context, inv *cli.Invocation) (*output.Result, error) {
			id := inv.Args[0]
			err := withSessionLock(ctx, inv, func(client *auth.Client) error {
				svc, err := services.NewHideMyEmailService(client)
				if err != nil {
					return err
				}
				return svc.Reactivate(ctx, id)
			})
			if err != nil {
				return nil, err
			}
			return &output.Result{Data: map[string]any{"anonymousId": id, "active": true}, Columns: inv.Command.Fields}, nil
		},
	}
}

func newHMEDeleteCommand() *cli.Command {
	return &cli.Command{
		Name:    "delete",
		Summary: "Permanently delete a Hide My Email alias (requires --yes)",
		Args: []cli.Arg{
			{Name: "anonymous-id", Required: true, Description: "Alias anonymousId"},
		},
		Flags: []cli.Flag{
			{Name: "yes", Type: cli.FlagBool, Description: "Confirm permanent deletion"},
		},
		Fields: []string{"anonymousId", "deleted"},
		Run: func(ctx context.Context, inv *cli.Invocation) (*output.Result, error) {
			if !inv.Bool("yes") {
				return nil, apperr.Usage("confirmation_required", "deleting a Hide My Email alias requires --yes")
			}
			id := inv.Args[0]
			err := withSessionLock(ctx, inv, func(client *auth.Client) error {
				svc, err := services.NewHideMyEmailService(client)
				if err != nil {
					return err
				}
				return svc.Delete(ctx, id)
			})
			if err != nil {
				return nil, err
			}
			return &output.Result{Data: map[string]any{"anonymousId": id, "deleted": true}, Columns: inv.Command.Fields}, nil
		},
	}
}
