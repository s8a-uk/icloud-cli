package commands

import (
	"context"

	"github.com/s8a-uk/icloud-cli/internal/cli"
	"github.com/s8a-uk/icloud-cli/internal/output"
)

func newAccountCommand() *cli.Command {
	return &cli.Command{
		Name:    "account",
		Summary: "Inspect iCloud account devices, storage quota, subscription plan, and family members",
		Subcommands: []*cli.Command{
			newAccountDevicesCommand(),
			newAccountStorageCommand(),
			newAccountPlanCommand(),
			newAccountFamilyCommand(),
		},
	}
}

func newAccountDevicesCommand() *cli.Command {
	return &cli.Command{
		Name:    "devices",
		Summary: "List paired Apple devices on the account",
		Fields:  []string{"name", "modelDisplayName", "model", "osVersion", "serialNumber"},
		Run: func(ctx context.Context, inv *cli.Invocation) (*output.Result, error) {
			svc, account, err := getRuntime(inv).resolveService(inv)
			if err != nil {
				return nil, err
			}
			list, err := svc.AccountDevices(ctx, account)
			if err != nil {
				return nil, err
			}
			return &output.Result{Data: list, Columns: inv.Command.Fields}, nil
		},
	}
}

func newAccountStorageCommand() *cli.Command {
	return &cli.Command{
		Name:    "storage",
		Summary: "Show iCloud storage usage and quota",
		Fields:  []string{"used_bytes", "total_bytes", "available_bytes", "used_percent", "quota_paid", "quota_almost_full", "quota_over"},
		Run: func(ctx context.Context, inv *cli.Invocation) (*output.Result, error) {
			svc, account, err := getRuntime(inv).resolveService(inv)
			if err != nil {
				return nil, err
			}
			usage, err := svc.AccountStorage(ctx, account)
			if err != nil {
				return nil, err
			}
			return &output.Result{Data: usage, Columns: inv.Command.Fields}, nil
		},
	}
}

func newAccountPlanCommand() *cli.Command {
	return &cli.Command{
		Name:    "plan",
		Summary: "Show iCloud storage subscription plan summary",
		Run: func(ctx context.Context, inv *cli.Invocation) (*output.Result, error) {
			svc, account, err := getRuntime(inv).resolveService(inv)
			if err != nil {
				return nil, err
			}
			plan, err := svc.AccountPlan(ctx, account)
			if err != nil {
				return nil, err
			}
			return &output.Result{Data: plan}, nil
		},
	}
}

func newAccountFamilyCommand() *cli.Command {
	return &cli.Command{
		Name:    "family",
		Summary: "List Family Sharing members",
		Fields:  []string{"fullName", "appleId", "ageClassification", "isOrganizer", "hasScreenTimeEnabled", "hasShareMyLocationEnabled", "dsid"},
		Run: func(ctx context.Context, inv *cli.Invocation) (*output.Result, error) {
			svc, account, err := getRuntime(inv).resolveService(inv)
			if err != nil {
				return nil, err
			}
			members, err := svc.AccountFamily(ctx, account)
			if err != nil {
				return nil, err
			}
			return &output.Result{Data: members, Columns: inv.Command.Fields}, nil
		},
	}
}
