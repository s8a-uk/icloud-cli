package commands

import (
	"context"
	"os"

	"github.com/s8a-uk/icloud-cli/internal/apperr"
	"github.com/s8a-uk/icloud-cli/internal/cli"
	"github.com/s8a-uk/icloud-cli/internal/config"
	"github.com/s8a-uk/icloud-cli/internal/output"
	"github.com/s8a-uk/icloud-cli/internal/service"
)

func newDevicesCommand() *cli.Command {
	return &cli.Command{
		Name:    "devices",
		Summary: "Inspect and act on Find My devices",
		Subcommands: []*cli.Command{
			newDevicesListCommand(),
			newDevicesGetCommand(),
			newDevicesLocateCommand(),
			newDevicesPlaySoundCommand(),
			newDevicesDisplayMessageCommand(),
			newDevicesLostModeCommand(),
		},
	}
}

func findMyPasswordProvider(inv *cli.Invocation) service.PasswordProvider {
	rt := getRuntime(inv)
	return func() (config.Secret, bool, error) {
		return optionalPasswordForReauth(rt, inv, "Apple ID password (for Find My): ")
	}
}

func newDevicesListCommand() *cli.Command {
	return &cli.Command{
		Name:    "list",
		Summary: "List Find My devices",
		Flags: []cli.Flag{
			{Name: "no-family", Type: cli.FlagBool, Description: "Exclude Family Sharing devices"},
			{Name: "locate", Type: cli.FlagBool, Description: "Request fresh location updates"},
			{Name: "password-file", Type: cli.FlagString, Description: "Optional private password file (0600 on Unix) for automatic Find My 450/421 re-auth"},
		},
		Fields: []string{"id", "name", "modelDisplayName", "rawDeviceModel", "deviceStatus", "batteryLevel", "batteryStatus", "lowPowerMode", "fmlyShare"},
		Run: func(ctx context.Context, inv *cli.Invocation) (*output.Result, error) {
			svc, account, err := getRuntime(inv).resolveService(inv)
			if err != nil {
				return nil, err
			}
			devices, err := svc.DevicesList(ctx, account, !inv.Bool("no-family"), inv.Bool("locate"), findMyPasswordProvider(inv))
			if err != nil {
				return nil, err
			}
			return &output.Result{Data: devices, Columns: inv.Command.Fields}, nil
		},
	}
}

func newDevicesGetCommand() *cli.Command {
	return &cli.Command{
		Name:    "get",
		Summary: "Get details for a single Find My device by ID or name",
		Args: []cli.Arg{
			{Name: "device", Required: true, Description: "Device ID or name"},
		},
		Flags: []cli.Flag{
			{Name: "no-family", Type: cli.FlagBool, Description: "Exclude Family Sharing devices"},
			{Name: "locate", Type: cli.FlagBool, Description: "Request fresh location update"},
			{Name: "password-file", Type: cli.FlagString, Description: "Optional private password file (0600 on Unix) for automatic Find My 450/421 re-auth"},
		},
		Fields: []string{"id", "name", "modelDisplayName", "rawDeviceModel", "deviceStatus", "batteryLevel", "batteryStatus", "lowPowerMode", "activationLocked", "fmlyShare", "features", "location"},
		Run: func(ctx context.Context, inv *cli.Invocation) (*output.Result, error) {
			svc, account, err := getRuntime(inv).resolveService(inv)
			if err != nil {
				return nil, err
			}
			dev, err := svc.DevicesFind(ctx, account, inv.Args[0], !inv.Bool("no-family"), inv.Bool("locate"), findMyPasswordProvider(inv))
			if err != nil {
				return nil, err
			}
			return &output.Result{Data: dev, Columns: inv.Command.Fields}, nil
		},
	}
}

func newDevicesLocateCommand() *cli.Command {
	return &cli.Command{
		Name:    "locate",
		Summary: "Fetch location of a Find My device",
		Args: []cli.Arg{
			{Name: "device", Required: true, Description: "Device ID or name"},
		},
		Flags: []cli.Flag{
			{Name: "no-family", Type: cli.FlagBool, Description: "Exclude Family Sharing devices"},
			{Name: "password-file", Type: cli.FlagString, Description: "Optional private password file (0600 on Unix) for automatic Find My 450/421 re-auth"},
		},
		Fields: []string{"id", "name", "latitude", "longitude", "altitude", "horizontalAccuracy", "timeStampISO", "timeStamp", "positionType", "isOld", "isInaccurate", "locationFinished", "address"},
		Run: func(ctx context.Context, inv *cli.Invocation) (*output.Result, error) {
			svc, account, err := getRuntime(inv).resolveService(inv)
			if err != nil {
				return nil, err
			}
			dev, err := svc.DevicesFind(ctx, account, inv.Args[0], !inv.Bool("no-family"), true, findMyPasswordProvider(inv))
			if err != nil {
				return nil, err
			}
			out := map[string]any{
				"id":   dev.ID,
				"name": dev.Name,
			}
			if dev.Location != nil {
				out["latitude"] = dev.Location.Latitude
				out["longitude"] = dev.Location.Longitude
				if dev.Location.Altitude != 0 {
					out["altitude"] = dev.Location.Altitude
				}
				out["horizontalAccuracy"] = dev.Location.HorizontalAccuracy
				if dev.Location.VerticalAccuracy != 0 {
					out["verticalAccuracy"] = dev.Location.VerticalAccuracy
				}
				out["timeStamp"] = dev.Location.TimeStamp
				if dev.Location.TimeStampISO != "" {
					out["timeStampISO"] = dev.Location.TimeStampISO
				}
				out["positionType"] = dev.Location.PositionType
				out["isOld"] = dev.Location.IsOld
				out["isInaccurate"] = dev.Location.IsInaccurate
				out["locationFinished"] = dev.Location.LocationFinished
				if dev.Location.Address != nil {
					out["address"] = dev.Location.Address
				}
			}
			return &output.Result{Data: out, Columns: inv.Command.Fields}, nil
		},
	}
}

func newDevicesPlaySoundCommand() *cli.Command {
	return &cli.Command{
		Name:    "play-sound",
		Summary: "Play a Find My alert sound on a device",
		Args: []cli.Arg{
			{Name: "device", Required: true, Description: "Device ID or name"},
		},
		Flags: []cli.Flag{
			{Name: "subject", Type: cli.FlagString, Default: "Find My iPhone Alert", Description: "Alert subject"},
			{Name: "password-file", Type: cli.FlagString, Description: "Optional private password file (0600 on Unix) for automatic Find My 450/421 re-auth"},
		},
		Fields: []string{"id", "name", "action", "subject"},
		Run: func(ctx context.Context, inv *cli.Invocation) (*output.Result, error) {
			svc, account, err := getRuntime(inv).resolveService(inv)
			if err != nil {
				return nil, err
			}
			subject := inv.String("subject")
			dev, err := svc.DevicesPlaySound(ctx, account, inv.Args[0], subject, findMyPasswordProvider(inv))
			if err != nil {
				return nil, err
			}
			return &output.Result{
				Data: map[string]any{
					"id":      dev.ID,
					"name":    dev.Name,
					"action":  "play_sound",
					"subject": subject,
				},
				Columns: inv.Command.Fields,
			}, nil
		},
	}
}

func newDevicesDisplayMessageCommand() *cli.Command {
	return &cli.Command{
		Name:    "display-message",
		Summary: "Display a message on a Find My device",
		Args: []cli.Arg{
			{Name: "device", Required: true, Description: "Device ID or name"},
		},
		Flags: []cli.Flag{
			{Name: "subject", Type: cli.FlagString, Default: "Find My iPhone Alert", Description: "Message subject"},
			{Name: "message", Type: cli.FlagString, Default: "This is a note", Description: "Message body text"},
			{Name: "sound", Type: cli.FlagBool, Description: "Also play a sound alert"},
			{Name: "vibrate", Type: cli.FlagBool, Description: "Vibrate device"},
			{Name: "strobe", Type: cli.FlagBool, Description: "Flash strobe light"},
			{Name: "password-file", Type: cli.FlagString, Description: "Optional private password file (0600 on Unix) for automatic Find My 450/421 re-auth"},
		},
		Fields: []string{"id", "name", "action", "subject", "message"},
		Run: func(ctx context.Context, inv *cli.Invocation) (*output.Result, error) {
			svc, account, err := getRuntime(inv).resolveService(inv)
			if err != nil {
				return nil, err
			}
			subject := inv.String("subject")
			message := inv.String("message")
			dev, err := svc.DevicesDisplayMessage(ctx, account, inv.Args[0], subject, message, inv.Bool("sound"), inv.Bool("vibrate"), inv.Bool("strobe"), findMyPasswordProvider(inv))
			if err != nil {
				return nil, err
			}
			return &output.Result{
				Data: map[string]any{
					"id":      dev.ID,
					"name":    dev.Name,
					"action":  "display_message",
					"subject": subject,
					"message": message,
				},
				Columns: inv.Command.Fields,
			}, nil
		},
	}
}

func newDevicesLostModeCommand() *cli.Command {
	return &cli.Command{
		Name:    "lost-mode",
		Summary: "Enable Lost Mode on a device (requires --yes)",
		Args: []cli.Arg{
			{Name: "device", Required: true, Description: "Device ID or name"},
		},
		Flags: []cli.Flag{
			{Name: "phone", Type: cli.FlagString, Description: "Contact phone number displayed on lock screen"},
			{Name: "message", Type: cli.FlagString, Default: "This device has been lost. Please call me.", Description: "Message displayed on lock screen"},
			{Name: "passcode-stdin", Type: cli.FlagBool, Description: "Read an optional new device passcode from stdin (kept out of argv and shell history)"},
			{Name: "yes", Type: cli.FlagBool, Description: "Confirm enabling Lost Mode"},
			{Name: "password-file", Type: cli.FlagString, Description: "Optional private password file (0600 on Unix) for automatic Find My 450/421 re-auth"},
		},
		Fields: []string{"id", "name", "action", "phone"},
		Run: func(ctx context.Context, inv *cli.Invocation) (*output.Result, error) {
			if !inv.Bool("yes") {
				return nil, apperr.Usage("confirmation_required", "enabling Lost Mode requires --yes")
			}
			phone := inv.String("phone")
			if phone == "" {
				return nil, apperr.Usage("missing_phone", "--phone is required for lost-mode")
			}
			passcode := ""
			if inv.Bool("passcode-stdin") {
				line, err := getRuntime(inv).readStdinLine()
				if err != nil {
					return nil, err
				}
				passcode = line
				if passcode == "" {
					return nil, apperr.Usage("empty_passcode", "passcode from stdin is empty")
				}
			}
			svc, account, err := getRuntime(inv).resolveService(inv)
			if err != nil {
				return nil, err
			}
			dev, err := svc.DevicesLostMode(ctx, account, inv.Args[0], phone, inv.String("message"), passcode, findMyPasswordProvider(inv))
			if err != nil {
				return nil, err
			}
			return &output.Result{
				Data: map[string]any{
					"id":     dev.ID,
					"name":   dev.Name,
					"action": "lost_mode_enabled",
					"phone":  phone,
				},
				Columns: inv.Command.Fields,
			}, nil
		},
	}
}

func optionalPasswordForReauth(rt *Runtime, inv *cli.Invocation, prompt string) (config.Secret, bool, error) {
	if pFile := inv.String("password-file"); pFile != "" {
		s, err := config.ReadSecretFile(pFile)
		return s, err == nil, err
	}
	if pFile := os.Getenv("ICLOUD_PASSWORD_FILE"); pFile != "" {
		s, err := config.ReadSecretFile(pFile)
		return s, err == nil, err
	}
	if rt != nil && rt.IsTTY && !inv.Bool("no-prompt") && rt.ReadPassword != nil {
		s, err := rt.ReadPassword(prompt)
		return s, err == nil, err
	}
	return config.Secret{}, false, nil
}
