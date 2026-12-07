package commands

import (
	"context"
	"strconv"

	"github.com/s8a-uk/icloud-cli/internal/apperr"
	"github.com/s8a-uk/icloud-cli/internal/cli"
	"github.com/s8a-uk/icloud-cli/internal/config"
	"github.com/s8a-uk/icloud-cli/internal/output"
	"github.com/s8a-uk/icloud-cli/internal/validate"
)

func newConfigCommand() *cli.Command {
	return &cli.Command{
		Name:    "config",
		Summary: "Inspect or update non-secret CLI configuration",
		Subcommands: []*cli.Command{
			newConfigShowCommand(),
			newConfigSetCommand(),
		},
	}
}

func newConfigShowCommand() *cli.Command {
	return &cli.Command{
		Name:    "show",
		Summary: "Show resolved configuration paths and settings",
		Fields:  []string{"config_file", "state_dir", "default_account", "china_mainland", "timeout_seconds"},
		Run: func(ctx context.Context, inv *cli.Invocation) (*output.Result, error) {
			rt := getRuntime(inv)
			paths, cfg, err := rt.resolvePaths(inv)
			if err != nil {
				return nil, err
			}
			return &output.Result{
				Data: map[string]any{
					"config_file":     paths.ConfigFile(),
					"state_dir":       paths.StateDir,
					"default_account": cfg.DefaultAccount,
					"china_mainland":  cfg.ChinaMainland,
					"timeout_seconds": cfg.TimeoutSeconds,
				},
				Columns: inv.Command.Fields,
			}, nil
		},
	}
}

func newConfigSetCommand() *cli.Command {
	return &cli.Command{
		Name:    "set",
		Summary: "Update config.json settings",
		Flags: []cli.Flag{
			{Name: "default-account", Type: cli.FlagString, Description: "Set default Apple ID account"},
			{Name: "timeout-seconds", Type: cli.FlagString, Description: "Set default HTTP timeout in seconds"},
		},
		Fields: []string{"config_file", "default_account", "china_mainland", "timeout_seconds"},
		Run: func(ctx context.Context, inv *cli.Invocation) (*output.Result, error) {
			rt := getRuntime(inv)
			paths, cfg, err := rt.resolvePaths(inv)
			if err != nil {
				return nil, err
			}

			changed := false
			if acc := inv.String("default-account"); acc != "" {
				if err := validate.AppleID(acc); err != nil {
					return nil, err
				}
				cfg.DefaultAccount = acc
				changed = true
			}
			if ts := inv.String("timeout-seconds"); ts != "" {
				n, err := strconv.Atoi(ts)
				if err != nil || n <= 0 {
					return nil, apperr.Usage("invalid_timeout", "--timeout-seconds must be a positive integer")
				}
				cfg.TimeoutSeconds = n
				changed = true
			}
			if inv.Bool("china-mainland") {
				cfg.ChinaMainland = true
				changed = true
			}
			if !changed {
				return nil, apperr.Usage("nothing_to_set", "specify at least one setting flag (e.g. --default-account, --timeout-seconds)")
			}

			if err := config.SaveFileConfig(paths.ConfigFile(), cfg); err != nil {
				return nil, err
			}
			return &output.Result{
				Data: map[string]any{
					"config_file":     paths.ConfigFile(),
					"default_account": cfg.DefaultAccount,
					"china_mainland":  cfg.ChinaMainland,
					"timeout_seconds": cfg.TimeoutSeconds,
				},
				Columns: inv.Command.Fields,
			}, nil
		},
	}
}
