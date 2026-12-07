package commands

import (
	"context"
	"os"

	"github.com/s8a-uk/icloud-cli/internal/cli"
	"github.com/s8a-uk/icloud-cli/internal/mcp"
	"github.com/s8a-uk/icloud-cli/internal/output"
	"github.com/s8a-uk/icloud-cli/internal/validate"
)

func newMCPCommand() *cli.Command {
	return &cli.Command{
		Name:    "mcp",
		Summary: "Run an MCP (Model Context Protocol) server over stdio",
		Description: "Serves iCloud tools over stdio JSON-RPC 2.0 for Claude Desktop and other MCP clients.\n" +
			"Read-only by default; pass --allow-write to expose tools that change iCloud data.\n" +
			"Uses saved sessions by default; pass --auth-web to also allow one-time localhost (127.0.0.1) browser sign-in.",
		Flags: []cli.Flag{
			{Name: "auth-web", Type: cli.FlagBool, Description: "Allow starting an ephemeral localhost (127.0.0.1) browser sign-in form for out-of-band login & 2FA"},
			{Name: "allow-write", Type: cli.FlagBool, Description: "Also expose write tools (Drive, Calendar, Reminders changes and Find My sound); read-only by default"},
			{Name: "heartbeat", Type: cli.FlagString, Default: "12m", Description: "Background /validate heartbeat interval (0s to disable)"},
		},
		Run: func(ctx context.Context, inv *cli.Invocation) (*output.Result, error) {
			rt := getRuntime(inv)
			paths, cfg, err := rt.resolvePaths(inv)
			if err != nil {
				return nil, err
			}
			timeout, err := rt.resolveTimeout(inv, cfg)
			if err != nil {
				return nil, err
			}
			hb, err := validate.Duration(inv.String("heartbeat"))
			if err != nil {
				return nil, err
			}

			account := inv.String("account")
			if account == "" {
				account = os.Getenv("ICLOUD_ACCOUNT")
			}
			if account == "" {
				account = cfg.DefaultAccount
			}

			srv := mcp.NewServer(mcp.ServerConfig{
				Stdin:             rt.Stdin,
				Stdout:            rt.Stdout,
				Stderr:            rt.Stderr,
				StateDir:          paths.StateDir,
				Account:           account,
				ChinaMainland:     inv.Bool("china-mainland") || cfg.ChinaMainland,
				Timeout:           timeout,
				AuthWeb:           inv.Bool("auth-web"),
				AllowWrite:        inv.Bool("allow-write"),
				HeartbeatInterval: hb,
				Endpoints:         rt.Endpoints,
				Now:               rt.now,
			})
			if err := srv.Serve(ctx); err != nil {
				return nil, err
			}
			return nil, nil
		},
	}
}
