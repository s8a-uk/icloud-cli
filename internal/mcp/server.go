package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/s8a-uk/icloud-cli/internal/apperr"
	"github.com/s8a-uk/icloud-cli/internal/buildinfo"
	"github.com/s8a-uk/icloud-cli/internal/config"
	"github.com/s8a-uk/icloud-cli/internal/icloud/auth"
	"github.com/s8a-uk/icloud-cli/internal/icloud/services"
	"github.com/s8a-uk/icloud-cli/internal/service"
)

const protocolVersion = "2024-11-05"

// ServerConfig configures the stdio MCP server.
type ServerConfig struct {
	Stdin             io.Reader
	Stdout            io.Writer
	Stderr            io.Writer
	StateDir          string
	Account           string
	ChinaMainland     bool
	Timeout           time.Duration
	AuthWeb           bool
	AllowWrite        bool // write tools are hidden and rejected unless explicitly allowed
	HeartbeatInterval time.Duration
	WebAuthTTL        time.Duration
	Endpoints         *auth.Endpoints
	Now               func() time.Time
}

// Server serves MCP JSON-RPC 2.0 over stdio, delegating all iCloud operations to internal/service.
type Server struct {
	cfg     ServerConfig
	svc     *service.App
	writeMu sync.Mutex

	webMu   sync.Mutex
	webAuth *WebAuthSession
}

// NewServer creates a new MCP Server backed by the shared application service layer.
func NewServer(cfg ServerConfig) *Server {
	if cfg.Timeout <= 0 {
		cfg.Timeout = config.DefaultTimeout
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Server{
		cfg: cfg,
		svc: service.New(service.Config{
			StateDir:      cfg.StateDir,
			ChinaMainland: cfg.ChinaMainland,
			Timeout:       cfg.Timeout,
			Endpoints:     cfg.Endpoints,
			Now:           cfg.Now,
			Stderr:        cfg.Stderr,
		}),
	}
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type toolDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

type toolContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type toolCallResult struct {
	Content []toolContent `json:"content"`
	IsError bool          `json:"isError,omitempty"`
}

// Serve runs the stdio JSON-RPC loop until stdin closes or ctx is canceled.
func (s *Server) Serve(ctx context.Context) error {
	defer s.closeWebAuth()

	if s.cfg.HeartbeatInterval > 0 {
		hbCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		go s.runHeartbeat(hbCtx)
	}

	scanner := bufio.NewScanner(s.cfg.Stdin)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)

	for scanner.Scan() {
		if ctx.Err() != nil {
			return nil
		}
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var req rpcRequest
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			_ = s.writeResponse(rpcResponse{
				JSONRPC: "2.0",
				ID:      json.RawMessage("null"),
				Error:   &rpcError{Code: -32700, Message: "parse error"},
			})
			continue
		}

		// Notifications have no ID and receive no response.
		if len(req.ID) == 0 || string(req.ID) == "null" {
			continue
		}

		resp := s.dispatch(ctx, &req)
		if err := s.writeResponse(resp); err != nil {
			return err
		}
	}
	return scanner.Err()
}

func (s *Server) runHeartbeat(ctx context.Context) {
	ticker := time.NewTicker(s.cfg.HeartbeatInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.svc.Heartbeat(ctx, s.cfg.Account)
		}
	}
}

func (s *Server) dispatch(ctx context.Context, req *rpcRequest) rpcResponse {
	switch req.Method {
	case "initialize":
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": protocolVersion,
				"capabilities": map[string]any{
					"tools": map[string]any{},
				},
				"serverInfo": map[string]any{
					"name":    "icloud-cli",
					"version": buildinfo.Version,
				},
			},
		}

	case "ping":
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}}

	case "tools/list":
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"tools": s.tools(),
			},
		}

	case "tools/call":
		var params struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return rpcResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   &rpcError{Code: -32602, Message: "invalid tools/call params"},
			}
		}
		res := s.callTool(ctx, params.Name, params.Arguments)
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: res}

	default:
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &rpcError{Code: -32601, Message: fmt.Sprintf("method not found: %s", req.Method)},
		}
	}
}

func (s *Server) tools() []toolDef {
	acctProp := map[string]any{
		"type":        "string",
		"description": "Apple ID (optional if configured as default)",
	}
	limitProp := map[string]any{
		"type":        "integer",
		"description": "Maximum number of items to return",
	}

	defs := []toolDef{
		{
			Name:        "icloud_auth_status",
			Description: "Show saved iCloud session status and cookie/trust deadlines without exposing secrets.",
			InputSchema: objSchema(map[string]any{"account": acctProp}, nil),
		},
		{
			Name:        "icloud_doctor",
			Description: "Validate iCloud session online and report available webservices.",
			InputSchema: objSchema(map[string]any{"account": acctProp}, nil),
		},
		{
			Name:        "icloud_account_storage",
			Description: "Show iCloud storage quota and usage breakdown.",
			InputSchema: objSchema(map[string]any{"account": acctProp}, nil),
		},
		{
			Name:        "icloud_account_plan",
			Description: "Show iCloud storage subscription plan summary.",
			InputSchema: objSchema(map[string]any{"account": acctProp}, nil),
		},
		{
			Name:        "icloud_account_devices",
			Description: "List paired Apple devices on the iCloud account.",
			InputSchema: objSchema(map[string]any{"account": acctProp}, nil),
		},
		{
			Name:        "icloud_account_family",
			Description: "List Family Sharing members on the iCloud account.",
			InputSchema: objSchema(map[string]any{"account": acctProp}, nil),
		},
		{
			Name:        "icloud_devices_list",
			Description: "List Find My devices (including family devices, battery, low power mode, activation lock, capabilities, and optional locations).",
			InputSchema: objSchema(map[string]any{
				"account": acctProp,
				"locate":  map[string]any{"type": "boolean", "description": "Request fresh location updates"},
			}, nil),
		},
		{
			Name:        "icloud_devices_get",
			Description: "Get full Find My details for a single device by ID or name (model, battery, lowPowerMode, activationLocked, features, audioChannels, location).",
			InputSchema: objSchema(map[string]any{
				"account": acctProp,
				"device":  map[string]any{"type": "string", "description": "Device ID or name"},
				"locate":  map[string]any{"type": "boolean", "description": "Request fresh location update"},
			}, []string{"device"}),
		},
		{
			Name:        "icloud_devices_locate",
			Description: "Get the current location of a Find My device by ID or name.",
			InputSchema: objSchema(map[string]any{
				"account": acctProp,
				"device":  map[string]any{"type": "string", "description": "Device ID or name"},
			}, []string{"device"}),
		},
		{
			Name:        "icloud_drive_ls",
			Description: "List files and folders in an iCloud Drive directory.",
			InputSchema: objSchema(map[string]any{
				"account": acctProp,
				"path":    map[string]any{"type": "string", "description": "Folder path (default: root)"},
			}, nil),
		},
		{
			Name:        "icloud_drive_trash_ls",
			Description: "List items currently in iCloud Drive Trash.",
			InputSchema: objSchema(map[string]any{"account": acctProp}, nil),
		},
		{
			Name:        "icloud_calendar_list",
			Description: "List iCloud calendar collections.",
			InputSchema: objSchema(map[string]any{"account": acctProp}, nil),
		},
		{
			Name:        "icloud_calendar_events",
			Description: "List iCloud calendar events in a date range (YYYY-MM-DD).",
			InputSchema: objSchema(map[string]any{
				"account": acctProp,
				"from":    map[string]any{"type": "string", "description": "Start date YYYY-MM-DD"},
				"to":      map[string]any{"type": "string", "description": "End date YYYY-MM-DD"},
				"tz":      map[string]any{"type": "string", "description": "IANA timezone (default UTC)"},
			}, nil),
		},
		{
			Name:        "icloud_calendar_get_event",
			Description: "Get full details of a single iCloud calendar event (description, invitees, alarms, etag).",
			InputSchema: objSchema(map[string]any{
				"account":  acctProp,
				"calendar": map[string]any{"type": "string", "description": "Calendar GUID or title"},
				"guid":     map[string]any{"type": "string", "description": "Event GUID"},
				"tz":       map[string]any{"type": "string", "description": "IANA timezone (default UTC)"},
			}, []string{"calendar", "guid"}),
		},
		{
			Name:        "icloud_contacts_list",
			Description: "List iCloud Contacts.",
			InputSchema: objSchema(map[string]any{"account": acctProp}, nil),
		},
		{
			Name:        "icloud_contacts_search",
			Description: "Search iCloud Contacts by name, company, email, phone, or notes.",
			InputSchema: objSchema(map[string]any{
				"account": acctProp,
				"query":   map[string]any{"type": "string", "description": "Case-insensitive search substring"},
			}, []string{"query"}),
		},
		{
			Name:        "icloud_photos_count",
			Description: "Return the exact total number of photos and videos in the iCloud Photos library (or a smart album) in a single request.",
			InputSchema: objSchema(map[string]any{
				"account":     acctProp,
				"smart_album": map[string]any{"type": "string", "description": "Optional smart album (favorites, videos, screenshots, live, panoramas, slomo, timelapse, hidden, deleted)"},
			}, nil),
		},
		{
			Name:        "icloud_photos_albums",
			Description: "List iCloud Photos albums.",
			InputSchema: objSchema(map[string]any{"account": acctProp, "limit": limitProp}, nil),
		},
		{
			Name:        "icloud_photos_list",
			Description: "List iCloud Photos assets with CPLAsset metadata (asset_date, is_favorite, duration), smart album / album filter, and pagination.",
			InputSchema: objSchema(map[string]any{
				"account":     acctProp,
				"limit":       limitProp,
				"offset":      map[string]any{"type": "integer", "description": "0-based starting rank for pagination (default 0)"},
				"smart_album": map[string]any{"type": "string", "description": "Optional smart album filter"},
				"album_id":    map[string]any{"type": "string", "description": "Optional custom album ID"},
			}, nil),
		},
		{
			Name:        "icloud_notes_folders",
			Description: "List iCloud Notes folders.",
			InputSchema: objSchema(map[string]any{"account": acctProp, "limit": limitProp}, nil),
		},
		{
			Name:        "icloud_notes_list",
			Description: "List recent iCloud Notes summaries (optionally filtered by folder ID or title).",
			InputSchema: objSchema(map[string]any{
				"account": acctProp,
				"folder":  map[string]any{"type": "string", "description": "Optional folder ID or title filter"},
				"limit":   limitProp,
			}, nil),
		},
		{
			Name:        "icloud_notes_get",
			Description: "Fetch and decode the full body text and attachments of an iCloud Note by ID.",
			InputSchema: objSchema(map[string]any{
				"account": acctProp,
				"id":      map[string]any{"type": "string", "description": "Note record ID"},
			}, []string{"id"}),
		},
		{
			Name:        "icloud_reminders_lists",
			Description: "List iCloud Reminders lists.",
			InputSchema: objSchema(map[string]any{"account": acctProp, "limit": limitProp}, nil),
		},
		{
			Name:        "icloud_reminders_list",
			Description: "List iCloud Reminders items (optionally filtered by list ID/name and completion state).",
			InputSchema: objSchema(map[string]any{
				"account":           acctProp,
				"list":              map[string]any{"type": "string", "description": "Optional list ID or name filter"},
				"include_completed": map[string]any{"type": "boolean", "description": "Include completed reminders (default false)"},
				"limit":             limitProp,
			}, nil),
		},
		{
			Name:        "icloud_hidemyemail_list",
			Description: "List iCloud+ Hide My Email aliases.",
			InputSchema: objSchema(map[string]any{"account": acctProp}, nil),
		},
		{
			Name:        "icloud_invites_list",
			Description: "List iCloud Invites events.",
			InputSchema: objSchema(map[string]any{"account": acctProp}, nil),
		},
	}

	if s.cfg.AuthWeb {
		defs = append([]toolDef{{
			Name:        "icloud_auth_start",
			Description: "Start a one-time localhost (127.0.0.1) browser sign-in page so the user can enter Apple ID password and 2FA code directly without sharing secrets in chat.",
			InputSchema: objSchema(map[string]any{"account": acctProp}, nil),
		}}, defs...)
	}

	if s.cfg.AllowWrite {
		defs = append(defs,
			toolDef{
				Name:        "icloud_drive_mkdir",
				Description: "Create a folder in iCloud Drive.",
				InputSchema: objSchema(map[string]any{
					"account": acctProp,
					"parent":  map[string]any{"type": "string", "description": "Parent folder path (use / for root)"},
					"name":    map[string]any{"type": "string", "description": "New folder name"},
				}, []string{"parent", "name"}),
			},
			toolDef{
				Name:        "icloud_drive_rename",
				Description: "Rename a file or folder in iCloud Drive.",
				InputSchema: objSchema(map[string]any{
					"account":  acctProp,
					"path":     map[string]any{"type": "string", "description": "Item path"},
					"new_name": map[string]any{"type": "string", "description": "New item name"},
				}, []string{"path", "new_name"}),
			},
			toolDef{
				Name:        "icloud_drive_trash",
				Description: "Move a file or folder in iCloud Drive to Trash.",
				InputSchema: objSchema(map[string]any{
					"account": acctProp,
					"path":    map[string]any{"type": "string", "description": "Item path"},
				}, []string{"path"}),
			},
			toolDef{
				Name:        "icloud_drive_mv",
				Description: "Move a file or folder in iCloud Drive to another folder.",
				InputSchema: objSchema(map[string]any{
					"account":     acctProp,
					"src":         map[string]any{"type": "string", "description": "Source item path"},
					"dest_folder": map[string]any{"type": "string", "description": "Destination folder path"},
				}, []string{"src", "dest_folder"}),
			},
			toolDef{
				Name:        "icloud_drive_recover",
				Description: "Restore an item from iCloud Drive Trash by name or drivewsid.",
				InputSchema: objSchema(map[string]any{
					"account": acctProp,
					"item":    map[string]any{"type": "string", "description": "Trash item name or drivewsid"},
				}, []string{"item"}),
			},
			toolDef{
				Name:        "icloud_devices_play_sound",
				Description: "Play a Find My alert sound on a device.",
				InputSchema: objSchema(map[string]any{
					"account": acctProp,
					"device":  map[string]any{"type": "string", "description": "Device ID or name"},
					"subject": map[string]any{"type": "string", "description": "Optional alert subject"},
				}, []string{"device"}),
			},
			toolDef{
				Name:        "icloud_calendar_add_event",
				Description: "Create a new event in an iCloud calendar.",
				InputSchema: objSchema(map[string]any{
					"account":       acctProp,
					"calendar":      map[string]any{"type": "string", "description": "Calendar GUID or title"},
					"title":         map[string]any{"type": "string", "description": "Event title"},
					"start":         map[string]any{"type": "string", "description": "Start datetime (YYYY-MM-DDTHH:MM or YYYY-MM-DD)"},
					"end":           map[string]any{"type": "string", "description": "End datetime (YYYY-MM-DDTHH:MM or YYYY-MM-DD)"},
					"all_day":       map[string]any{"type": "boolean", "description": "Create as an all-day event"},
					"location":      map[string]any{"type": "string", "description": "Event location"},
					"description":   map[string]any{"type": "string", "description": "Event description"},
					"alarm_minutes": map[string]any{"type": "integer", "description": "Alarm N minutes before start"},
					"tz":            map[string]any{"type": "string", "description": "IANA timezone (default UTC)"},
				}, []string{"calendar", "title", "start"}),
			},
			toolDef{
				Name:        "icloud_calendar_delete_event",
				Description: "Delete an event from an iCloud calendar.",
				InputSchema: objSchema(map[string]any{
					"account":  acctProp,
					"calendar": map[string]any{"type": "string", "description": "Calendar GUID or title"},
					"guid":     map[string]any{"type": "string", "description": "Event GUID"},
					"tz":       map[string]any{"type": "string", "description": "IANA timezone (default UTC)"},
				}, []string{"calendar", "guid"}),
			},
			toolDef{
				Name:        "icloud_reminders_add",
				Description: "Create a new iCloud Reminder.",
				InputSchema: objSchema(map[string]any{
					"account":  acctProp,
					"title":    map[string]any{"type": "string", "description": "Reminder title"},
					"list":     map[string]any{"type": "string", "description": "Optional list ID or name"},
					"notes":    map[string]any{"type": "string", "description": "Optional notes"},
					"priority": map[string]any{"type": "integer", "description": "Priority (0=none, 1=high, 5=medium, 9=low)"},
					"due":      map[string]any{"type": "string", "description": "Optional due datetime (YYYY-MM-DDTHH:MM or YYYY-MM-DD)"},
				}, []string{"title"}),
			},
			toolDef{
				Name:        "icloud_reminders_complete",
				Description: "Mark an iCloud Reminder as completed or incomplete.",
				InputSchema: objSchema(map[string]any{
					"account":   acctProp,
					"id":        map[string]any{"type": "string", "description": "Reminder ID"},
					"completed": map[string]any{"type": "boolean", "description": "true to complete, false to uncomplete (default true)"},
				}, []string{"id"}),
			},
			toolDef{
				Name:        "icloud_reminders_delete",
				Description: "Delete an iCloud Reminder.",
				InputSchema: objSchema(map[string]any{
					"account": acctProp,
					"id":      map[string]any{"type": "string", "description": "Reminder ID"},
				}, []string{"id"}),
			},
		)
	}

	return defs
}

func (s *Server) callTool(ctx context.Context, name string, args map[string]any) toolCallResult {
	if args == nil {
		args = map[string]any{}
	}
	account := strArg(args, "account")
	if account == "" {
		account = s.cfg.Account
	}

	if name == "icloud_auth_start" {
		if !s.cfg.AuthWeb {
			return errToolResult(apperr.Usage("auth_web_disabled", "local web auth is disabled; start server with 'icloud mcp --auth-web'"))
		}
		sess, err := s.ensureWebAuth(account)
		if err != nil {
			return errToolResult(apperr.As(err))
		}
		return okToolResult(map[string]any{
			"url":        sess.URL(),
			"expires_at": sess.ExpiresAt().Format(time.RFC3339),
			"note":       "Open this localhost URL in your browser to sign in to iCloud. Do not enter your Apple ID password or 2FA code in chat.",
		})
	}

	if account == "" {
		return errToolResult(apperr.Usage("missing_account", "Apple ID is required (pass account argument, --account, ICLOUD_ACCOUNT, or set default_account)"))
	}

	data, err := s.executeTool(ctx, name, account, args)
	if err != nil {
		ae := apperr.As(err)
		if ae.ExitCode == apperr.ExitAuth && s.cfg.AuthWeb {
			if sess, wErr := s.ensureWebAuth(account); wErr == nil {
				return okErrorWithAuthURL(ae, sess)
			}
		}
		return errToolResult(ae)
	}
	return okToolResult(data)
}

func (s *Server) executeTool(ctx context.Context, name, account string, args map[string]any) (any, error) {
	if !s.cfg.AllowWrite {
		switch name {
		case "icloud_drive_mkdir", "icloud_drive_rename", "icloud_drive_mv", "icloud_drive_trash", "icloud_drive_recover", "icloud_devices_play_sound", "icloud_calendar_add_event", "icloud_calendar_delete_event", "icloud_reminders_add", "icloud_reminders_complete", "icloud_reminders_delete":
			return nil, apperr.Rejected("read_only", fmt.Sprintf("tool %q is a write tool; start the server with 'icloud mcp --allow-write' to enable it", name), 0)
		}
	}

	switch name {
	case "icloud_auth_status":
		return s.svc.AuthStatus(ctx, account, false)
	case "icloud_doctor":
		return s.svc.Doctor(ctx, account, false)
	case "icloud_account_storage":
		return s.svc.AccountStorage(ctx, account)
	case "icloud_account_plan":
		return s.svc.AccountPlan(ctx, account)
	case "icloud_account_devices":
		return s.svc.AccountDevices(ctx, account)
	case "icloud_account_family":
		return s.svc.AccountFamily(ctx, account)
	case "icloud_devices_list":
		return s.svc.DevicesList(ctx, account, true, boolArg(args, "locate"), nil)
	case "icloud_devices_get":
		devQuery := strArg(args, "device")
		if devQuery == "" {
			return nil, apperr.Usage("missing_device", "device argument is required")
		}
		return s.svc.DevicesFind(ctx, account, devQuery, true, boolArg(args, "locate"), nil)
	case "icloud_devices_locate":
		devQuery := strArg(args, "device")
		if devQuery == "" {
			return nil, apperr.Usage("missing_device", "device argument is required")
		}
		dev, err := s.svc.DevicesFind(ctx, account, devQuery, true, true, nil)
		if err != nil {
			return nil, err
		}
		return map[string]any{"id": dev.ID, "name": dev.Name, "location": dev.Location}, nil
	case "icloud_devices_play_sound":
		devQuery := strArg(args, "device")
		if devQuery == "" {
			return nil, apperr.Usage("missing_device", "device argument is required")
		}
		dev, err := s.svc.DevicesPlaySound(ctx, account, devQuery, strArg(args, "subject"), nil)
		if err != nil {
			return nil, err
		}
		return map[string]any{"id": dev.ID, "name": dev.Name, "action": "play_sound"}, nil
	case "icloud_drive_ls":
		return s.svc.DriveList(ctx, account, strArg(args, "path"))
	case "icloud_drive_trash_ls":
		return s.svc.DriveTrashList(ctx, account)
	case "icloud_drive_mv":
		src, dst := strArg(args, "src"), strArg(args, "dest_folder")
		if src == "" || dst == "" {
			return nil, apperr.Usage("missing_argument", "src and dest_folder are required")
		}
		err := s.svc.DriveMove(ctx, account, src, dst)
		return map[string]any{"src": src, "dest_folder": dst, "moved": true}, err
	case "icloud_drive_recover":
		it := strArg(args, "item")
		if it == "" {
			return nil, apperr.Usage("missing_argument", "item is required")
		}
		rec, err := s.svc.DriveRecover(ctx, account, it)
		if err != nil {
			return nil, err
		}
		return map[string]any{"name": rec.FullName(), "drivewsid": rec.DriveWSID, "recovered": true}, nil
	case "icloud_drive_mkdir":
		parent, folderName := strArg(args, "parent"), strArg(args, "name")
		if parent == "" || folderName == "" {
			return nil, apperr.Usage("missing_argument", "parent and name are required")
		}
		err := s.svc.DriveMkdir(ctx, account, parent, folderName)
		return map[string]any{"parent": parent, "name": folderName, "created": true}, err
	case "icloud_drive_rename":
		p, newName := strArg(args, "path"), strArg(args, "new_name")
		if p == "" || newName == "" {
			return nil, apperr.Usage("missing_argument", "path and new_name are required")
		}
		err := s.svc.DriveRename(ctx, account, p, newName)
		return map[string]any{"path": p, "new_name": newName, "renamed": true}, err
	case "icloud_drive_trash":
		p := strArg(args, "path")
		if p == "" {
			return nil, apperr.Usage("missing_argument", "path is required")
		}
		err := s.svc.DriveTrash(ctx, account, p)
		return map[string]any{"path": p, "trashed": true}, err
	case "icloud_calendar_list":
		return s.svc.CalendarList(ctx, account, "UTC")
	case "icloud_calendar_events":
		return s.svc.CalendarEvents(ctx, account, strArg(args, "from"), strArg(args, "to"), strArg(args, "tz"))
	case "icloud_calendar_get_event":
		cal, guid := strArg(args, "calendar"), strArg(args, "guid")
		if cal == "" || guid == "" {
			return nil, apperr.Usage("missing_argument", "calendar and guid are required")
		}
		return s.svc.CalendarGetEvent(ctx, account, cal, guid, strArg(args, "tz"))
	case "icloud_calendar_add_event":
		cal, title, startStr := strArg(args, "calendar"), strArg(args, "title"), strArg(args, "start")
		if cal == "" || title == "" || startStr == "" {
			return nil, apperr.Usage("missing_argument", "calendar, title, and start are required")
		}
		allDay := boolArg(args, "all_day")
		start, err := parseMCPDateTime(startStr)
		if err != nil {
			return nil, apperr.Usage("invalid_start", fmt.Sprintf("invalid start %q", startStr))
		}
		var end time.Time
		if endStr := strArg(args, "end"); endStr != "" {
			end, err = parseMCPDateTime(endStr)
			if err != nil {
				return nil, apperr.Usage("invalid_end", fmt.Sprintf("invalid end %q", endStr))
			}
		} else if allDay {
			end = start.AddDate(0, 0, 1)
		} else {
			end = start.Add(time.Hour)
		}
		return s.svc.CalendarAddEvent(ctx, account, services.CalendarEventInput{
			CalendarGUID: cal,
			Title:        title,
			Start:        start,
			End:          end,
			AllDay:       allDay,
			Location:     strArg(args, "location"),
			Description:  strArg(args, "description"),
			TZ:           strArg(args, "tz"),
			AlarmMinutes: intArg(args, "alarm_minutes", 0),
		})
	case "icloud_calendar_delete_event":
		cal, guid := strArg(args, "calendar"), strArg(args, "guid")
		if cal == "" || guid == "" {
			return nil, apperr.Usage("missing_argument", "calendar and guid are required")
		}
		err := s.svc.CalendarDeleteEvent(ctx, account, cal, guid, strArg(args, "tz"))
		return map[string]any{"calendar": cal, "guid": guid, "deleted": true}, err
	case "icloud_contacts_list":
		return s.svc.ContactsList(ctx, account)
	case "icloud_contacts_search":
		q := strArg(args, "query")
		if q == "" {
			return nil, apperr.Usage("missing_argument", "query is required")
		}
		return s.svc.ContactsSearch(ctx, account, q)
	case "icloud_photos_count":
		smart := strArg(args, "smart_album")
		count, err := s.svc.PhotosCount(ctx, account, smart)
		if err != nil {
			return nil, err
		}
		out := map[string]any{"account": account, "count": count}
		if smart != "" {
			out["smart_album"] = smart
		}
		return out, nil
	case "icloud_photos_albums":
		return s.svc.PhotosAlbums(ctx, account, intArg(args, "limit", 50))
	case "icloud_photos_list":
		return s.svc.PhotosList(ctx, account, services.PhotoListOptions{
			Limit:      intArg(args, "limit", 50),
			Offset:     intArg(args, "offset", 0),
			SmartAlbum: strArg(args, "smart_album"),
			AlbumID:    strArg(args, "album_id"),
		})
	case "icloud_notes_folders":
		return s.svc.NotesFolders(ctx, account, intArg(args, "limit", 50))
	case "icloud_notes_list":
		return s.svc.NotesList(ctx, account, strArg(args, "folder"), intArg(args, "limit", 50))
	case "icloud_notes_get":
		id := strArg(args, "id")
		if id == "" {
			return nil, apperr.Usage("missing_argument", "id is required")
		}
		return s.svc.NotesGet(ctx, account, id)
	case "icloud_reminders_lists":
		return s.svc.RemindersLists(ctx, account, intArg(args, "limit", 50))
	case "icloud_reminders_list":
		return s.svc.RemindersList(ctx, account, services.ReminderListOptions{
			List:             strArg(args, "list"),
			IncludeCompleted: boolArg(args, "include_completed"),
			Limit:            intArg(args, "limit", 50),
		})
	case "icloud_reminders_add":
		title := strArg(args, "title")
		if title == "" {
			return nil, apperr.Usage("missing_argument", "title is required")
		}
		var due *time.Time
		if dueStr := strArg(args, "due"); dueStr != "" {
			t, err := parseMCPDateTime(dueStr)
			if err != nil {
				return nil, apperr.Usage("invalid_due", fmt.Sprintf("invalid due %q", dueStr))
			}
			due = &t
		}
		return s.svc.RemindersAdd(ctx, account, services.ReminderAddInput{
			List:     strArg(args, "list"),
			Title:    title,
			Notes:    strArg(args, "notes"),
			Priority: int64(intArg(args, "priority", 0)),
			DueDate:  due,
		})
	case "icloud_reminders_complete":
		id := strArg(args, "id")
		if id == "" {
			return nil, apperr.Usage("missing_argument", "id is required")
		}
		completed := true
		if _, ok := args["completed"]; ok {
			completed = boolArg(args, "completed")
		}
		return s.svc.RemindersComplete(ctx, account, id, completed)
	case "icloud_reminders_delete":
		id := strArg(args, "id")
		if id == "" {
			return nil, apperr.Usage("missing_argument", "id is required")
		}
		err := s.svc.RemindersDelete(ctx, account, id)
		return map[string]any{"id": id, "deleted": true}, err
	case "icloud_hidemyemail_list":
		return s.svc.HMEList(ctx, account)
	case "icloud_invites_list":
		return s.svc.InvitesList(ctx, account)
	default:
		return nil, apperr.NotFound("unknown_tool", fmt.Sprintf("unknown MCP tool %q", name))
	}
}

func (s *Server) ensureWebAuth(account string) (*WebAuthSession, error) {
	s.webMu.Lock()
	defer s.webMu.Unlock()
	if s.webAuth != nil && s.webAuth.IsActive() {
		return s.webAuth, nil
	}
	if s.webAuth != nil {
		s.webAuth.Close()
	}
	sess, err := StartWebAuth(WebAuthConfig{
		StateDir:       s.cfg.StateDir,
		DefaultAccount: account,
		ChinaMainland:  s.cfg.ChinaMainland,
		Timeout:        s.cfg.Timeout,
		TTL:            s.cfg.WebAuthTTL,
		Endpoints:      s.cfg.Endpoints,
		Now:            s.cfg.Now,
	})
	if err != nil {
		return nil, err
	}
	s.webAuth = sess
	return sess, nil
}

func (s *Server) closeWebAuth() {
	s.webMu.Lock()
	defer s.webMu.Unlock()
	if s.webAuth != nil {
		s.webAuth.Close()
		s.webAuth = nil
	}
}

func (s *Server) writeResponse(resp rpcResponse) error {
	b, err := json.Marshal(resp)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err = s.cfg.Stdout.Write(b)
	return err
}

func okToolResult(data any) toolCallResult {
	b, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return errToolResult(apperr.Internal(err))
	}
	return toolCallResult{
		Content: []toolContent{{Type: "text", Text: string(b)}},
	}
}

func errToolResult(ae *apperr.Error) toolCallResult {
	return toolCallResult{
		Content: []toolContent{{Type: "text", Text: ae.MarshalJSONLine()}},
		IsError: true,
	}
}

func okErrorWithAuthURL(ae *apperr.Error, sess *WebAuthSession) toolCallResult {
	payload := map[string]any{
		"error":      ae,
		"auth_url":   sess.URL(),
		"expires_at": sess.ExpiresAt().Format(time.RFC3339),
		"hint":       "Open auth_url in a local browser to sign in to iCloud without sharing credentials in chat, then retry the tool.",
	}
	b, _ := json.MarshalIndent(payload, "", "  ")
	return toolCallResult{
		Content: []toolContent{{Type: "text", Text: string(b)}},
		IsError: true,
	}
}

func objSchema(props map[string]any, required []string) map[string]any {
	s := map[string]any{
		"type":       "object",
		"properties": props,
	}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

func strArg(args map[string]any, k string) string {
	v, _ := args[k].(string)
	return strings.TrimSpace(v)
}

func boolArg(args map[string]any, k string) bool {
	v, _ := args[k].(bool)
	return v
}

func intArg(args map[string]any, k string, def int) int {
	switch v := args[k].(type) {
	case float64:
		if int(v) > 0 {
			return int(v)
		}
	case int:
		if v > 0 {
			return v
		}
	}
	return def
}

func parseMCPDateTime(s string) (time.Time, error) {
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
