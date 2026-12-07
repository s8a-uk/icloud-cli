package services

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/s8a-uk/icloud-cli/internal/apperr"
	"github.com/s8a-uk/icloud-cli/internal/icloud/auth"
)

// FindMyDevice represents a device entry returned by Apple's FMIP API.
type FindMyDevice struct {
	ID               string          `json:"id"`
	Name             string          `json:"name"`
	DeviceDisplay    string          `json:"deviceDisplayName,omitempty"`
	ModelDisplay     string          `json:"modelDisplayName,omitempty"`
	DeviceModel      string          `json:"deviceModel,omitempty"`
	RawDeviceModel   string          `json:"rawDeviceModel,omitempty"`
	DeviceClass      string          `json:"deviceClass,omitempty"`
	DeviceColor      string          `json:"deviceColor,omitempty"`
	DeviceStatus     string          `json:"deviceStatus,omitempty"`
	BatteryLevel     float64         `json:"batteryLevel"`
	BatteryStatus    string          `json:"batteryStatus,omitempty"`
	LowPowerMode     bool            `json:"lowPowerMode,omitempty"`
	IsMac            bool            `json:"isMac,omitempty"`
	ThisDevice       bool            `json:"thisDevice,omitempty"`
	FamilyShare      bool            `json:"fmlyShare,omitempty"`
	PersonID         string          `json:"prsId,omitempty"`
	ActivationLocked bool            `json:"activationLocked,omitempty"`
	PasscodeLength   int             `json:"passcodeLength,omitempty"`
	LocationEnabled  bool            `json:"locationEnabled,omitempty"`
	LocationCapable  bool            `json:"locationCapable,omitempty"`
	LocFoundEnabled  bool            `json:"locFoundEnabled,omitempty"`
	IsLocating       bool            `json:"isLocating,omitempty"`
	LostModeCap      bool            `json:"lostModeCapable,omitempty"`
	LostModeOn       bool            `json:"lostModeEnabled,omitempty"`
	LostTimestamp    string          `json:"lostTimestamp,omitempty"`
	CanWipeAfterLock bool            `json:"canWipeAfterLock,omitempty"`
	WipedTimestamp   int64           `json:"wipedTimestamp,omitempty"`
	DarkWake         bool            `json:"darkWake,omitempty"`
	Features         map[string]bool `json:"features,omitempty"`
	AudioChannels    []any           `json:"audioChannels,omitempty"`
	Location         *FindMyLocation `json:"location,omitempty"`
}

// FindMyAddress holds reverse-geocoded address info when returned by Apple FMIP.
type FindMyAddress struct {
	FormattedAddressLines []string `json:"formattedAddressLines,omitempty"`
	StreetName            string   `json:"streetName,omitempty"`
	StreetAddress         string   `json:"streetAddress,omitempty"`
	Locality              string   `json:"locality,omitempty"`
	AdministrativeArea    string   `json:"administrativeArea,omitempty"`
	Country               string   `json:"country,omitempty"`
	CountryCode           string   `json:"countryCode,omitempty"`
	PostalCode            string   `json:"postalCode,omitempty"`
}

// FindMyLocation holds coordinates and metadata for a Find My device.
type FindMyLocation struct {
	Latitude           float64        `json:"latitude"`
	Longitude          float64        `json:"longitude"`
	Altitude           float64        `json:"altitude,omitempty"`
	HorizontalAccuracy float64        `json:"horizontalAccuracy,omitempty"`
	VerticalAccuracy   float64        `json:"verticalAccuracy,omitempty"`
	FloorLevel         int            `json:"floorLevel,omitempty"`
	TimeStamp          int64          `json:"timeStamp,omitempty"`
	TimeStampISO       string         `json:"timeStampISO,omitempty"`
	PositionType       string         `json:"positionType,omitempty"`
	LocationType       string         `json:"locationType,omitempty"`
	IsOld              bool           `json:"isOld,omitempty"`
	IsInaccurate       bool           `json:"isInaccurate,omitempty"`
	LocationFinished   bool           `json:"locationFinished,omitempty"`
	Address            *FindMyAddress `json:"address,omitempty"`
}

// FindMyService wraps Apple's Find My (FMIP) web endpoints.
type FindMyService struct {
	authClient *auth.Client
	rootURL    string
	serverCtx  map[string]any
}

// NewFindMyService creates a FindMyService using the resolved "findme" webservice URL.
func NewFindMyService(authClient *auth.Client) (*FindMyService, error) {
	ws, ok := authClient.Data.Webservices["findme"]
	if !ok || ws.URL == "" {
		return nil, apperr.NotFound("webservice_unavailable", "findme webservice URL is not available in session").
			WithHint("run: icloud auth status --check")
	}
	return &FindMyService{
		authClient: authClient,
		rootURL:    strings.TrimRight(ws.URL, "/") + "/fmipservice/client/web",
	}, nil
}

// ListDevices fetches all Find My devices. When locate is true, it requests fresh locations.
func (s *FindMyService) ListDevices(ctx context.Context, withFamily, locate bool) ([]FindMyDevice, error) {
	devices, err := s.refreshOnce(ctx, withFamily, false)
	if err != nil {
		return nil, err
	}
	if locate && s.serverCtx != nil {
		return s.refreshOnce(ctx, withFamily, true)
	}
	return devices, nil
}

func (s *FindMyService) refreshOnce(ctx context.Context, withFamily, locate bool) ([]FindMyDevice, error) {
	clientCtx := map[string]any{
		"appName":           "iCloud Find (Web)",
		"appVersion":        "2.0",
		"apiVersion":        "3.0",
		"deviceListVersion": 1,
		"fmly":              withFamily,
		"timezone":          "UTC",
		"inactiveTime":      0,
	}
	payload := map[string]any{
		"clientContext": clientCtx,
	}

	endpoint := s.rootURL + "/initClient"
	if s.serverCtx != nil {
		endpoint = s.rootURL + "/refreshClient"
		payload["serverContext"] = s.serverCtx
		if locate {
			payload["isUpdatingAllLocations"] = true
			clientCtx["shouldLocate"] = true
			clientCtx["selectedDevice"] = "all"
		}
	}

	body, err := s.postJSON(ctx, endpoint, payload)
	if err != nil {
		return nil, err
	}

	var resp struct {
		ServerContext map[string]any `json:"serverContext"`
		Content       []FindMyDevice `json:"content"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, apperr.Server("invalid JSON response from Find My", 200)
	}
	if resp.ServerContext != nil {
		if _, has := resp.ServerContext["theftLoss"]; has {
			resp.ServerContext["theftLoss"] = nil
		}
		s.serverCtx = resp.ServerContext
	}
	for i := range resp.Content {
		if loc := resp.Content[i].Location; loc != nil && loc.TimeStamp > 0 {
			loc.TimeStampISO = time.UnixMilli(loc.TimeStamp).UTC().Format(time.RFC3339)
		}
	}
	return resp.Content, nil
}

// FindDevice looks up a device by exact ID or case-insensitive name.
func (s *FindMyService) FindDevice(ctx context.Context, query string, withFamily, locate bool) (*FindMyDevice, error) {
	devices, err := s.ListDevices(ctx, withFamily, locate)
	if err != nil {
		return nil, err
	}
	for i := range devices {
		if devices[i].ID == query {
			return &devices[i], nil
		}
	}
	q := strings.ToLower(strings.TrimSpace(query))
	for i := range devices {
		if strings.ToLower(devices[i].Name) == q {
			return &devices[i], nil
		}
	}
	return nil, apperr.NotFound("device_not_found", fmt.Sprintf("Find My device %q not found", query))
}

// PlaySound triggers a sound alert on the target device.
func (s *FindMyService) PlaySound(ctx context.Context, deviceID, subject string) error {
	if subject == "" {
		subject = "Find My iPhone Alert"
	}
	payload := map[string]any{
		"device":        deviceID,
		"subject":       subject,
		"clientContext": map[string]any{"fmly": true},
	}
	_, err := s.postJSON(ctx, s.rootURL+"/playSound", payload)
	return err
}

// DisplayMessage sends a message (with optional sound/vibrate/strobe) to the target device.
func (s *FindMyService) DisplayMessage(ctx context.Context, deviceID, subject, message string, sound, vibrate, strobe bool) error {
	if subject == "" {
		subject = "Find My iPhone Alert"
	}
	if message == "" {
		message = "This is a note"
	}
	payload := map[string]any{
		"device":   deviceID,
		"subject":  subject,
		"userText": true,
		"text":     message,
		"sound":    sound,
		"vibrate":  vibrate,
		"strobe":   strobe,
	}
	_, err := s.postJSON(ctx, s.rootURL+"/sendMessage", payload)
	return err
}

// LostMode enables Lost Mode on the target device.
func (s *FindMyService) LostMode(ctx context.Context, deviceID, phoneNumber, message, passcode string) error {
	if message == "" {
		message = "This device has been lost. Please call me."
	}
	payload := map[string]any{
		"device":          deviceID,
		"ownerNbr":        phoneNumber,
		"text":            message,
		"userText":        true,
		"lostModeEnabled": true,
		"trackingEnabled": true,
		"passcode":        passcode,
	}
	_, err := s.postJSON(ctx, s.rootURL+"/lostDevice", payload)
	return err
}

func (s *FindMyService) postJSON(ctx context.Context, targetURL string, payload any) ([]byte, error) {
	finalURL, err := appendServiceParams(targetURL, s.authClient)
	if err != nil {
		return nil, err
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return nil, apperr.Internal(err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, finalURL, bytes.NewReader(b))
	if err != nil {
		return nil, apperr.Internal(err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", s.authClient.Endpoints.Home)
	req.Header.Set("Referer", s.authClient.Endpoints.Home+"/")

	resp, err := s.authClient.HTTP.Do(req)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return nil, &apperr.Error{Code: "interrupted", Message: "request interrupted", ExitCode: apperr.ExitInterrupted, Err: err}
		}
		return nil, apperr.Network("Find My request failed", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, apperr.Network("failed to read Find My response", err)
	}

	if resp.StatusCode == 450 || resp.StatusCode == 421 || resp.StatusCode == http.StatusUnauthorized {
		return nil, apperr.Auth("findmy_reauth_required", fmt.Sprintf("Find My requires re-authentication (HTTP %d)", resp.StatusCode), resp.StatusCode).
			WithHint("pass --password-file or run: icloud auth login")
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		return nil, apperr.RateLimited("Find My rate limited (HTTP 429)", resp.StatusCode)
	}
	if resp.StatusCode >= 500 {
		return nil, apperr.Server(fmt.Sprintf("Find My service error (HTTP %d)", resp.StatusCode), resp.StatusCode)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, apperr.Rejected(fmt.Sprintf("http_%d", resp.StatusCode), fmt.Sprintf("Find My rejected request (HTTP %d)", resp.StatusCode), resp.StatusCode)
	}
	return body, nil
}
