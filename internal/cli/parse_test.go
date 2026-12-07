package cli

import (
	"context"
	"testing"

	"github.com/s8a-uk/icloud-cli/internal/apperr"
	"github.com/s8a-uk/icloud-cli/internal/output"
)

func testRoot() *Command {
	return &Command{
		Name:    "icloud",
		Summary: "root",
		Subcommands: []*Command{
			{
				Name:    "echo",
				Summary: "echo args",
				Args: []Arg{
					{Name: "item", Required: true},
				},
				Flags: []Flag{
					{Name: "force", Type: FlagBool},
					{Name: "mode", Type: FlagString, Default: "fast", Enum: []string{"fast", "safe"}},
				},
				Run: func(ctx context.Context, inv *Invocation) (*output.Result, error) {
					return &output.Result{Data: inv.Args}, nil
				},
			},
		},
	}
}

func TestParseStrictRules(t *testing.T) {
	root := testRoot()

	// Valid parse with --flag=value and -- terminator
	res, err := Parse(root, []string{"echo", "--mode=safe", "--force", "--", "--literal"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Invocation.String("mode") != "safe" || !res.Invocation.Bool("force") {
		t.Fatalf("unexpected flags: %+v %+v", res.Invocation.Flags, res.Invocation.BoolFlags)
	}
	if len(res.Invocation.Args) != 1 || res.Invocation.Args[0] != "--literal" {
		t.Fatalf("unexpected args: %v", res.Invocation.Args)
	}

	cases := []struct {
		name string
		args []string
		code string
	}{
		{"bool with value", []string{"echo", "--force=false", "x"}, "invalid_flag_value"},
		{"short bundling", []string{"echo", "-qv", "x"}, "invalid_flag"},
		{"single dash long", []string{"echo", "-mode", "fast", "x"}, "invalid_flag"},
		{"bad enum", []string{"echo", "--mode", "turbo", "x"}, "invalid_flag_value"},
		{"unknown flag", []string{"echo", "--bogus", "x"}, "unknown_flag"},
		{"missing arg", []string{"echo"}, "missing_argument"},
		{"unknown command", []string{"nope"}, "unknown_command"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse(root, tc.args)
			if err == nil {
				t.Fatalf("expected error for %v", tc.args)
			}
			ae := apperr.As(err)
			if ae.ExitCode != apperr.ExitUsage || ae.Code != tc.code {
				t.Fatalf("expected ExitUsage/%s, got %d/%s", tc.code, ae.ExitCode, ae.Code)
			}
		})
	}
}
