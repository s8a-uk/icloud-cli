package commands

import (
	"context"

	"github.com/s8a-uk/icloud-cli/internal/cli"
	"github.com/s8a-uk/icloud-cli/internal/output"
)

func newDoctorCommand() *cli.Command {
	return &cli.Command{
		Name:    "doctor",
		Summary: "Diagnose local session permissions, trust deadlines, and webservice availability",
		Flags: []cli.Flag{
			{Name: "offline", Type: cli.FlagBool, Description: "Skip online /validate check"},
		},
		Fields: []string{"account", "ok", "session_exists", "validated_online", "trust_deadline", "webservices_count"},
		Run: func(ctx context.Context, inv *cli.Invocation) (*output.Result, error) {
			svc, account, err := getRuntime(inv).resolveService(inv)
			if err != nil {
				return nil, err
			}
			out, err := svc.Doctor(ctx, account, inv.Bool("offline"))
			if err != nil {
				return nil, err
			}
			return &output.Result{Data: out, Columns: inv.Command.Fields}, nil
		},
	}
}
