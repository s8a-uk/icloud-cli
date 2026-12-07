package commands

import (
	"context"
	"strconv"

	"github.com/s8a-uk/icloud-cli/internal/apperr"
	"github.com/s8a-uk/icloud-cli/internal/cli"
	"github.com/s8a-uk/icloud-cli/internal/output"
)

func newNotesCommand() *cli.Command {
	return &cli.Command{
		Name:    "notes",
		Summary: "Browse and read iCloud Notes via CloudKit",
		Subcommands: []*cli.Command{
			newNotesFoldersCommand(),
			newNotesListCommand(),
			newNotesGetCommand(),
		},
	}
}

func newNotesFoldersCommand() *cli.Command {
	return &cli.Command{
		Name:    "folders",
		Summary: "List iCloud Notes folders",
		Flags: []cli.Flag{
			{Name: "limit", Type: cli.FlagString, Default: "50", Description: "Maximum number of folders to return"},
		},
		Fields: []string{"id", "title"},
		Run: func(ctx context.Context, inv *cli.Invocation) (*output.Result, error) {
			limit, err := strconv.Atoi(inv.String("limit"))
			if err != nil || limit <= 0 {
				return nil, apperr.Usage("invalid_limit", "--limit must be a positive integer")
			}
			svc, account, err := getRuntime(inv).resolveService(inv)
			if err != nil {
				return nil, err
			}
			folders, err := svc.NotesFolders(ctx, account, limit)
			if err != nil {
				return nil, err
			}
			return &output.Result{Data: folders, Columns: inv.Command.Fields}, nil
		},
	}
}

func newNotesListCommand() *cli.Command {
	return &cli.Command{
		Name:    "list",
		Summary: "List iCloud Notes summaries",
		Flags: []cli.Flag{
			{Name: "folder", Type: cli.FlagString, Description: "Filter by folder ID or title"},
			{Name: "limit", Type: cli.FlagString, Default: "50", Description: "Maximum number of notes to return"},
		},
		Fields: []string{"id", "title", "modified_at", "locked", "snippet"},
		Run: func(ctx context.Context, inv *cli.Invocation) (*output.Result, error) {
			limit, err := strconv.Atoi(inv.String("limit"))
			if err != nil || limit <= 0 {
				return nil, apperr.Usage("invalid_limit", "--limit must be a positive integer")
			}
			svc, account, err := getRuntime(inv).resolveService(inv)
			if err != nil {
				return nil, err
			}
			notes, err := svc.NotesList(ctx, account, inv.String("folder"), limit)
			if err != nil {
				return nil, err
			}
			return &output.Result{Data: notes, Columns: inv.Command.Fields}, nil
		},
	}
}

func newNotesGetCommand() *cli.Command {
	return &cli.Command{
		Name:    "get",
		Summary: "Fetch and decode the full body text of an iCloud Note",
		Args: []cli.Arg{
			{Name: "id", Required: true, Description: "Note record ID (from 'icloud notes list')"},
		},
		Fields: []string{"id", "title", "modified_at", "locked", "folder_id", "body"},
		Run: func(ctx context.Context, inv *cli.Invocation) (*output.Result, error) {
			svc, account, err := getRuntime(inv).resolveService(inv)
			if err != nil {
				return nil, err
			}
			note, err := svc.NotesGet(ctx, account, inv.Args[0])
			if err != nil {
				return nil, err
			}
			return &output.Result{Data: note, Columns: inv.Command.Fields}, nil
		},
	}
}
