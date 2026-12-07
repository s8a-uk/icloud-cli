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

func newCalendarCommand() *cli.Command {
	return &cli.Command{
		Name:    "calendar",
		Summary: "Manage iCloud calendars and events",
		Subcommands: []*cli.Command{
			newCalendarListCommand(),
			newCalendarAddCalendarCommand(),
			newCalendarRemoveCalendarCommand(),
			newCalendarEventsCommand(),
			newCalendarGetEventCommand(),
			newCalendarAddEventCommand(),
			newCalendarDeleteEventCommand(),
		},
	}
}

func newCalendarListCommand() *cli.Command {
	return &cli.Command{
		Name:    "list",
		Summary: "List iCloud calendar collections",
		Flags: []cli.Flag{
			{Name: "tz", Type: cli.FlagString, Default: "UTC", Description: "IANA timezone name"},
		},
		Fields: []string{"guid", "title", "color", "readOnly"},
		Run: func(ctx context.Context, inv *cli.Invocation) (*output.Result, error) {
			svc, account, err := getRuntime(inv).resolveService(inv)
			if err != nil {
				return nil, err
			}
			cols, err := svc.CalendarList(ctx, account, inv.String("tz"))
			if err != nil {
				return nil, err
			}
			return &output.Result{Data: cols, Columns: inv.Command.Fields}, nil
		},
	}
}

func newCalendarAddCalendarCommand() *cli.Command {
	return &cli.Command{
		Name:    "add-calendar",
		Summary: "Create a new iCloud calendar collection",
		Args: []cli.Arg{
			{Name: "title", Required: true, Description: "Calendar title"},
		},
		Flags: []cli.Flag{
			{Name: "color", Type: cli.FlagString, Description: "Hex color (e.g. #1a73e8; random if omitted)"},
			{Name: "tz", Type: cli.FlagString, Default: "UTC", Description: "IANA timezone name"},
		},
		Fields: []string{"guid", "title", "color"},
		Run: func(ctx context.Context, inv *cli.Invocation) (*output.Result, error) {
			svc, account, err := getRuntime(inv).resolveService(inv)
			if err != nil {
				return nil, err
			}
			cal, err := svc.CalendarAdd(ctx, account, inv.Args[0], inv.String("color"), inv.String("tz"))
			if err != nil {
				return nil, err
			}
			return &output.Result{Data: cal, Columns: inv.Command.Fields}, nil
		},
	}
}

func newCalendarRemoveCalendarCommand() *cli.Command {
	return &cli.Command{
		Name:    "remove-calendar",
		Summary: "Delete an iCloud calendar collection",
		Args: []cli.Arg{
			{Name: "calendar", Required: true, Description: "Calendar GUID or title"},
		},
		Flags: []cli.Flag{
			{Name: "yes", Type: cli.FlagBool, Description: "Confirm permanent deletion of the calendar"},
			{Name: "tz", Type: cli.FlagString, Default: "UTC", Description: "IANA timezone name"},
		},
		Fields: []string{"guid", "title", "removed"},
		Run: func(ctx context.Context, inv *cli.Invocation) (*output.Result, error) {
			if !inv.Bool("yes") {
				return nil, apperr.Usage("confirmation_required", "calendar remove-calendar permanently deletes a calendar; pass --yes to confirm")
			}
			svc, account, err := getRuntime(inv).resolveService(inv)
			if err != nil {
				return nil, err
			}
			cal, err := svc.CalendarRemove(ctx, account, inv.Args[0], inv.String("tz"))
			if err != nil {
				return nil, err
			}
			return &output.Result{
				Data:    map[string]any{"guid": cal.GUID, "title": cal.Title, "removed": true},
				Columns: inv.Command.Fields,
			}, nil
		},
	}
}

func newCalendarEventsCommand() *cli.Command {
	return &cli.Command{
		Name:    "events",
		Summary: "List iCloud calendar events in a date range",
		Flags: []cli.Flag{
			{Name: "from", Type: cli.FlagString, Description: "Start date (YYYY-MM-DD, default: 1st of current month)"},
			{Name: "to", Type: cli.FlagString, Description: "End date inclusive (YYYY-MM-DD, default: last day of current month)"},
			{Name: "tz", Type: cli.FlagString, Default: "UTC", Description: "IANA timezone name"},
		},
		Fields: []string{"guid", "title", "start_iso", "end_iso", "allDay", "location", "pGuid"},
		Run: func(ctx context.Context, inv *cli.Invocation) (*output.Result, error) {
			svc, account, err := getRuntime(inv).resolveService(inv)
			if err != nil {
				return nil, err
			}
			events, err := svc.CalendarEvents(ctx, account, inv.String("from"), inv.String("to"), inv.String("tz"))
			if err != nil {
				return nil, err
			}
			return &output.Result{Data: events, Columns: inv.Command.Fields}, nil
		},
	}
}

func newCalendarGetEventCommand() *cli.Command {
	return &cli.Command{
		Name:    "get-event",
		Summary: "Show full details of a single calendar event",
		Args: []cli.Arg{
			{Name: "calendar", Required: true, Description: "Calendar GUID or title"},
			{Name: "guid", Required: true, Description: "Event GUID"},
		},
		Flags: []cli.Flag{
			{Name: "tz", Type: cli.FlagString, Default: "UTC", Description: "IANA timezone name"},
		},
		Fields: []string{"guid", "pGuid", "title", "start_iso", "end_iso", "allDay", "location", "description", "etag"},
		Run: func(ctx context.Context, inv *cli.Invocation) (*output.Result, error) {
			svc, account, err := getRuntime(inv).resolveService(inv)
			if err != nil {
				return nil, err
			}
			ev, err := svc.CalendarGetEvent(ctx, account, inv.Args[0], inv.Args[1], inv.String("tz"))
			if err != nil {
				return nil, err
			}
			return &output.Result{Data: ev, Columns: inv.Command.Fields}, nil
		},
	}
}

func newCalendarAddEventCommand() *cli.Command {
	return &cli.Command{
		Name:    "add-event",
		Summary: "Create a new event in an iCloud calendar",
		Args: []cli.Arg{
			{Name: "calendar", Required: true, Description: "Calendar GUID or title"},
			{Name: "title", Required: true, Description: "Event title"},
		},
		Flags: []cli.Flag{
			{Name: "start", Type: cli.FlagString, Description: "Start datetime (YYYY-MM-DDTHH:MM or YYYY-MM-DD, default: next hour)"},
			{Name: "end", Type: cli.FlagString, Description: "End datetime (YYYY-MM-DDTHH:MM or YYYY-MM-DD, default: start + 1h)"},
			{Name: "all-day", Type: cli.FlagBool, Description: "Create as an all-day event"},
			{Name: "location", Type: cli.FlagString, Description: "Event location"},
			{Name: "description", Type: cli.FlagString, Description: "Event description / notes"},
			{Name: "invitees", Type: cli.FlagString, Description: "Comma-separated invitee email addresses"},
			{Name: "alarm-minutes", Type: cli.FlagString, Default: "0", Description: "Add an alarm N minutes before start"},
			{Name: "tz", Type: cli.FlagString, Default: "UTC", Description: "IANA timezone name"},
		},
		Fields: []string{"guid", "pGuid", "title", "start_iso", "end_iso", "location"},
		Run: func(ctx context.Context, inv *cli.Invocation) (*output.Result, error) {
			allDay := inv.Bool("all-day")
			start, end, err := parseEventTimes(inv.String("start"), inv.String("end"), allDay)
			if err != nil {
				return nil, err
			}
			var invitees []string
			if raw := strings.TrimSpace(inv.String("invitees")); raw != "" {
				for _, part := range strings.Split(raw, ",") {
					if e := strings.TrimSpace(part); e != "" {
						invitees = append(invitees, e)
					}
				}
			}
			alarmMins := 0
			if raw := strings.TrimSpace(inv.String("alarm-minutes")); raw != "" && raw != "0" {
				n, err := strconv.Atoi(raw)
				if err != nil || n < 0 {
					return nil, apperr.Usage("invalid_alarm", fmt.Sprintf("invalid --alarm-minutes %q", raw))
				}
				alarmMins = n
			}
			svc, account, err := getRuntime(inv).resolveService(inv)
			if err != nil {
				return nil, err
			}
			ev, err := svc.CalendarAddEvent(ctx, account, services.CalendarEventInput{
				CalendarGUID: inv.Args[0],
				Title:        inv.Args[1],
				Start:        start,
				End:          end,
				AllDay:       allDay,
				Location:     inv.String("location"),
				Description:  inv.String("description"),
				TZ:           inv.String("tz"),
				Invitees:     invitees,
				AlarmMinutes: alarmMins,
			})
			if err != nil {
				return nil, err
			}
			return &output.Result{Data: ev, Columns: inv.Command.Fields}, nil
		},
	}
}

func newCalendarDeleteEventCommand() *cli.Command {
	return &cli.Command{
		Name:    "delete-event",
		Summary: "Delete an event from an iCloud calendar",
		Args: []cli.Arg{
			{Name: "calendar", Required: true, Description: "Calendar GUID or title"},
			{Name: "guid", Required: true, Description: "Event GUID"},
		},
		Flags: []cli.Flag{
			{Name: "yes", Type: cli.FlagBool, Description: "Confirm deletion of the event"},
			{Name: "tz", Type: cli.FlagString, Default: "UTC", Description: "IANA timezone name"},
		},
		Fields: []string{"calendar", "guid", "deleted"},
		Run: func(ctx context.Context, inv *cli.Invocation) (*output.Result, error) {
			if !inv.Bool("yes") {
				return nil, apperr.Usage("confirmation_required", "calendar delete-event deletes an event; pass --yes to confirm")
			}
			svc, account, err := getRuntime(inv).resolveService(inv)
			if err != nil {
				return nil, err
			}
			if err := svc.CalendarDeleteEvent(ctx, account, inv.Args[0], inv.Args[1], inv.String("tz")); err != nil {
				return nil, err
			}
			return &output.Result{
				Data:    map[string]any{"calendar": inv.Args[0], "guid": inv.Args[1], "deleted": true},
				Columns: inv.Command.Fields,
			}, nil
		},
	}
}

func parseEventTimes(startStr, endStr string, allDay bool) (time.Time, time.Time, error) {
	now := time.Now().UTC().Truncate(time.Hour).Add(time.Hour)
	var start time.Time
	var err error
	if strings.TrimSpace(startStr) == "" {
		start = now
	} else {
		start, err = parseFlexibleDateTime(startStr)
		if err != nil {
			return time.Time{}, time.Time{}, apperr.Usage("invalid_start", fmt.Sprintf("invalid --start %q (use YYYY-MM-DDTHH:MM or YYYY-MM-DD)", startStr))
		}
	}
	var end time.Time
	if strings.TrimSpace(endStr) == "" {
		if allDay {
			end = start.AddDate(0, 0, 1)
		} else {
			end = start.Add(time.Hour)
		}
	} else {
		end, err = parseFlexibleDateTime(endStr)
		if err != nil {
			return time.Time{}, time.Time{}, apperr.Usage("invalid_end", fmt.Sprintf("invalid --end %q (use YYYY-MM-DDTHH:MM or YYYY-MM-DD)", endStr))
		}
	}
	return start, end, nil
}

func parseFlexibleDateTime(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	layouts := []string{
		time.RFC3339,
		"2006-01-02T15:04:05",
		"2006-01-02T15:04",
		"2006-01-02 15:04:05",
		"2006-01-02 15:04",
		"2006-01-02",
	}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, s); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("unrecognized datetime %q", s)
}
