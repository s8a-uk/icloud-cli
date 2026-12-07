package app

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/s8a-uk/icloud-cli/internal/apperr"
	"github.com/s8a-uk/icloud-cli/internal/cli"
	"github.com/s8a-uk/icloud-cli/internal/commands"
	"github.com/s8a-uk/icloud-cli/internal/config"
	"github.com/s8a-uk/icloud-cli/internal/icloud/auth"
	"github.com/s8a-uk/icloud-cli/internal/output"
	"github.com/s8a-uk/icloud-cli/internal/validate"
)

// Options configures an app.Run execution.
type Options struct {
	Stdin        io.Reader
	Stdout       io.Writer
	Stderr       io.Writer
	IsTTY        bool
	ReadPassword func(prompt string) (config.Secret, error)
	Now          func() time.Time
	Endpoints    *auth.Endpoints
}

// Run parses args, executes the matched command, renders output/errors, and returns the exit code.
func Run(ctx context.Context, args []string, opts Options) int {
	root := commands.NewRootCommand()

	// Default format depends on TTY; overridden after parse if flags specify otherwise.
	format := output.FormatJSON
	if opts.IsTTY {
		format = output.FormatTable
	}

	parsed, err := cli.Parse(root, args)
	if err != nil {
		return emitError(opts.Stderr, apperr.As(err), format)
	}

	inv := parsed.Invocation
	format = resolveFormat(inv, opts.IsTTY)

	if parsed.Help {
		_, _ = io.WriteString(opts.Stdout, cli.RenderHelp(inv.Path, inv.Command))
		return apperr.ExitOK
	}

	fields, err := validate.Fields(inv.String("fields"))
	if err != nil {
		return emitError(opts.Stderr, apperr.As(err), format)
	}

	inv.Env = &commands.Runtime{
		Stdin:        opts.Stdin,
		Stdout:       opts.Stdout,
		Stderr:       opts.Stderr,
		IsTTY:        opts.IsTTY,
		ReadPassword: opts.ReadPassword,
		Now:          opts.Now,
		Endpoints:    opts.Endpoints,
		Root:         root,
	}

	res, err := inv.Command.Run(ctx, inv)
	if err != nil {
		return emitError(opts.Stderr, apperr.As(err), format)
	}

	if err := output.Render(opts.Stdout, res, format, fields); err != nil {
		return emitError(opts.Stderr, apperr.As(err), format)
	}
	return apperr.ExitOK
}

func resolveFormat(inv *cli.Invocation, isTTY bool) output.Format {
	if inv.Bool("json") {
		return output.FormatJSON
	}
	if f := inv.String("format"); f != "" {
		return output.Format(f)
	}
	// schema always defaults to JSON even on a TTY.
	if len(inv.Path) >= 2 && inv.Path[1] == "schema" {
		return output.FormatJSON
	}
	if isTTY {
		return output.FormatTable
	}
	return output.FormatJSON
}

func emitError(stderr io.Writer, ae *apperr.Error, format output.Format) int {
	if stderr != nil {
		if format == output.FormatJSON || format == output.FormatNDJSON {
			fmt.Fprintln(stderr, ae.MarshalJSONLine())
		} else {
			fmt.Fprintf(stderr, "error [%s]: %s\n", ae.Code, output.Clean(ae.Message, false))
			if ae.Hint != "" {
				fmt.Fprintf(stderr, "hint: %s\n", output.Clean(ae.Hint, false))
			}
		}
	}
	if ae.ExitCode == 0 {
		return apperr.ExitInternal
	}
	return ae.ExitCode
}
