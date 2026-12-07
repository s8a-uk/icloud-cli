package commands

import (
	"context"

	"github.com/s8a-uk/icloud-cli/internal/buildinfo"
	"github.com/s8a-uk/icloud-cli/internal/cli"
	"github.com/s8a-uk/icloud-cli/internal/output"
)

func newVersionCommand() *cli.Command {
	return &cli.Command{
		Name:    "version",
		Summary: "Print CLI version and schema version",
		Fields:  []string{"version", "schema_version"},
		Run: func(ctx context.Context, inv *cli.Invocation) (*output.Result, error) {
			return &output.Result{
				Data: map[string]any{
					"version":        buildinfo.Version,
					"schema_version": cli.SchemaVersion,
				},
				Columns: inv.Command.Fields,
			}, nil
		},
	}
}

func newSchemaCommand() *cli.Command {
	return &cli.Command{
		Name:    "schema",
		Summary: "Print machine-readable CLI command schema as JSON",
		Args: []cli.Arg{
			{Name: "command", Required: false, Variadic: true, Description: "Optional command path to inspect"},
		},
		Run: func(ctx context.Context, inv *cli.Invocation) (*output.Result, error) {
			rt := getRuntime(inv)
			target, err := cli.ResolvePath(rt.Root, inv.Args)
			if err != nil {
				return nil, err
			}
			return &output.Result{
				Data: cli.SchemaDocument{
					SchemaVersion: cli.SchemaVersion,
					GlobalFlags:   cli.GlobalFlags(),
					Command:       target,
				},
			}, nil
		},
	}
}

func newCompletionCommand() *cli.Command {
	return &cli.Command{
		Name:    "completion",
		Summary: "Generate static shell completion script",
		Args: []cli.Arg{
			{Name: "shell", Required: true, Values: []string{"bash", "zsh", "fish", "powershell"}, Description: "Target shell"},
		},
		Run: func(ctx context.Context, inv *cli.Invocation) (*output.Result, error) {
			rt := getRuntime(inv)
			script, err := cli.RenderCompletion(rt.Root, inv.Args[0])
			if err != nil {
				return nil, err
			}
			return &output.Result{RawText: script}, nil
		},
	}
}

// NewRootCommand builds the complete icloud CLI command tree.
func NewRootCommand() *cli.Command {
	return &cli.Command{
		Name:        "icloud",
		Summary:     "Zero-dependency CLI client for Apple iCloud",
		Description: "Manage iCloud authentication, trust token renewal, and iCloud services from the command line.",
		Subcommands: []*cli.Command{
			newAuthCommand(),
			newDevicesCommand(),
			newAccountCommand(),
			newDriveCommand(),
			newCalendarCommand(),
			newContactsCommand(),
			newRemindersCommand(),
			newNotesCommand(),
			newPhotosCommand(),
			newHideMyEmailCommand(),
			newInvitesCommand(),
			newMailCommand(),
			newMCPCommand(),
			newConfigCommand(),
			newDoctorCommand(),
			newSchemaCommand(),
			newCompletionCommand(),
			newVersionCommand(),
		},
	}
}
