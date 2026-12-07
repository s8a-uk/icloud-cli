package commands

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/s8a-uk/icloud-cli/internal/apperr"
	"github.com/s8a-uk/icloud-cli/internal/cli"
	"github.com/s8a-uk/icloud-cli/internal/icloud/services"
	"github.com/s8a-uk/icloud-cli/internal/output"
)

func newRemindersCommand() *cli.Command {
	return &cli.Command{
		Name:    "reminders",
		Summary: "Manage iCloud Reminders lists and items via CloudKit",
		Subcommands: []*cli.Command{
			newRemindersListsCommand(),
			newRemindersListCommand(),
			newRemindersAddCommand(),
			newRemindersCompleteCommand(),
			newRemindersDeleteCommand(),
		},
	}
}

func newRemindersListsCommand() *cli.Command {
	return &cli.Command{
		Name:    "lists",
		Summary: "List iCloud Reminders lists",
		Flags: []cli.Flag{
			{Name: "limit", Type: cli.FlagString, Default: "50", Description: "Maximum number of lists to return"},
		},
		Fields: []string{"id", "name", "color", "count"},
		Run: func(ctx context.Context, inv *cli.Invocation) (*output.Result, error) {
			limit, err := strconv.Atoi(inv.String("limit"))
			if err != nil || limit <= 0 {
				return nil, apperr.Usage("invalid_limit", "--limit must be a positive integer")
			}
			svc, account, err := getRuntime(inv).resolveService(inv)
			if err != nil {
				return nil, err
			}
			lists, err := svc.RemindersLists(ctx, account, limit)
			if err != nil {
				return nil, err
			}
			return &output.Result{Data: lists, Columns: inv.Command.Fields}, nil
		},
	}
}

func newRemindersListCommand() *cli.Command {
	return &cli.Command{
		Name:    "list",
		Summary: "List iCloud Reminders items",
		Flags: []cli.Flag{
			{Name: "list", Type: cli.FlagString, Description: "Filter by list ID or name"},
			{Name: "include-completed", Type: cli.FlagBool, Description: "Include completed reminders"},
			{Name: "limit", Type: cli.FlagString, Default: "50", Description: "Maximum number of reminders to return"},
		},
		Fields: []string{"id", "title", "due_date", "completed", "priority", "list_id"},
		Run: func(ctx context.Context, inv *cli.Invocation) (*output.Result, error) {
			limit, err := strconv.Atoi(inv.String("limit"))
			if err != nil || limit <= 0 {
				return nil, apperr.Usage("invalid_limit", "--limit must be a positive integer")
			}
			svc, account, err := getRuntime(inv).resolveService(inv)
			if err != nil {
				return nil, err
			}
			items, err := svc.RemindersList(ctx, account, services.ReminderListOptions{
				List:             inv.String("list"),
				IncludeCompleted: inv.Bool("include-completed"),
				Limit:            limit,
			})
			if err != nil {
				return nil, err
			}
			return &output.Result{Data: items, Columns: inv.Command.Fields}, nil
		},
	}
}

func newRemindersAddCommand() *cli.Command {
	return &cli.Command{
		Name:    "add",
		Summary: "Create a new iCloud Reminder",
		Args: []cli.Arg{
			{Name: "title", Required: true, Description: "Reminder title"},
		},
		Flags: []cli.Flag{
			{Name: "list", Type: cli.FlagString, Description: "Target list ID or name"},
			{Name: "notes", Type: cli.FlagString, Description: "Optional notes / description"},
			{Name: "priority", Type: cli.FlagString, Default: "0", Description: "Priority (0=none, 1=high, 5=medium, 9=low)"},
			{Name: "due", Type: cli.FlagString, Description: "Due datetime (YYYY-MM-DDTHH:MM or YYYY-MM-DD, UTC)"},
		},
		Fields: []string{"id", "title", "due_date", "priority", "list_id"},
		Run: func(ctx context.Context, inv *cli.Invocation) (*output.Result, error) {
			prio, err := strconv.ParseInt(strings.TrimSpace(inv.String("priority")), 10, 64)
			if err != nil || prio < 0 || prio > 9 {
				return nil, apperr.Usage("invalid_priority", "--priority must be an integer between 0 and 9")
			}
			var due *time.Time
			if raw := strings.TrimSpace(inv.String("due")); raw != "" {
				t, err := parseFlexibleDateTime(raw)
				if err != nil {
					return nil, apperr.Usage("invalid_due", fmt.Sprintf("invalid --due %q (use YYYY-MM-DDTHH:MM or YYYY-MM-DD)", raw))
				}
				due = &t
			}
			svc, account, err := getRuntime(inv).resolveService(inv)
			if err != nil {
				return nil, err
			}
			item, err := svc.RemindersAdd(ctx, account, services.ReminderAddInput{
				List:     inv.String("list"),
				Title:    inv.Args[0],
				Notes:    inv.String("notes"),
				Priority: prio,
				DueDate:  due,
			})
			if err != nil {
				return nil, err
			}
			return &output.Result{Data: item, Columns: inv.Command.Fields}, nil
		},
	}
}

func newRemindersCompleteCommand() *cli.Command {
	return &cli.Command{
		Name:    "complete",
		Summary: "Mark an iCloud Reminder as completed (or uncompleted)",
		Args: []cli.Arg{
			{Name: "id", Required: true, Description: "Reminder ID"},
		},
		Flags: []cli.Flag{
			{Name: "uncomplete", Type: cli.FlagBool, Description: "Mark as incomplete instead of completed"},
		},
		Fields: []string{"id", "title", "completed"},
		Run: func(ctx context.Context, inv *cli.Invocation) (*output.Result, error) {
			svc, account, err := getRuntime(inv).resolveService(inv)
			if err != nil {
				return nil, err
			}
			item, err := svc.RemindersComplete(ctx, account, inv.Args[0], !inv.Bool("uncomplete"))
			if err != nil {
				return nil, err
			}
			return &output.Result{Data: item, Columns: inv.Command.Fields}, nil
		},
	}
}

func newRemindersDeleteCommand() *cli.Command {
	return &cli.Command{
		Name:    "delete",
		Summary: "Delete an iCloud Reminder",
		Args: []cli.Arg{
			{Name: "id", Required: true, Description: "Reminder ID"},
		},
		Flags: []cli.Flag{
			{Name: "yes", Type: cli.FlagBool, Description: "Confirm deletion of the reminder"},
		},
		Fields: []string{"id", "deleted"},
		Run: func(ctx context.Context, inv *cli.Invocation) (*output.Result, error) {
			if !inv.Bool("yes") {
				return nil, apperr.Usage("confirmation_required", "reminders delete deletes a reminder; pass --yes to confirm")
			}
			svc, account, err := getRuntime(inv).resolveService(inv)
			if err != nil {
				return nil, err
			}
			if err := svc.RemindersDelete(ctx, account, inv.Args[0]); err != nil {
				return nil, err
			}
			return &output.Result{
				Data:    map[string]any{"id": inv.Args[0], "deleted": true},
				Columns: inv.Command.Fields,
			}, nil
		},
	}
}
