package services

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/s8a-uk/icloud-cli/internal/apperr"
	"github.com/s8a-uk/icloud-cli/internal/icloud/auth"
)

// HideMyEmailAlias represents one Hide My Email address.
type HideMyEmailAlias struct {
	AnonymousID    string `json:"anonymousId"`
	HME            string `json:"hme"`
	Label          string `json:"label"`
	Note           string `json:"note,omitempty"`
	Domain         string `json:"domain,omitempty"`
	IsActive       bool   `json:"isActive"`
	CreateTS       int64  `json:"createTimestamp,omitempty"`
	ForwardToEmail string `json:"forwardToEmail,omitempty"`
}

// HideMyEmailService wraps Apple's premiummailsettings /v1/hme and /v2/hme endpoints.
type HideMyEmailService struct {
	authClient *auth.Client
	rootURL    string
}

// NewHideMyEmailService creates a HideMyEmailService from webservices.premiummailsettings.
func NewHideMyEmailService(authClient *auth.Client) (*HideMyEmailService, error) {
	ws, ok := authClient.Data.Webservices["premiummailsettings"]
	if !ok || ws.URL == "" {
		return nil, apperr.NotFound("webservice_unavailable", "premiummailsettings webservice URL is not available (requires iCloud+)").
			WithHint("run: icloud auth status --check")
	}
	return &HideMyEmailService{
		authClient: authClient,
		rootURL:    strings.TrimRight(ws.URL, "/"),
	}, nil
}

// List returns all Hide My Email aliases.
func (s *HideMyEmailService) List(ctx context.Context) ([]HideMyEmailAlias, error) {
	body, err := doServiceRequest(ctx, s.authClient, http.MethodGet, s.rootURL+"/v2/hme/list", nil, "")
	if err != nil {
		return nil, err
	}
	var resp struct {
		Result struct {
			HMEEmails []HideMyEmailAlias `json:"hmeEmails"`
		} `json:"result"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, apperr.Server("invalid JSON response from /v2/hme/list", 200)
	}
	return resp.Result.HMEEmails, nil
}

// Generate creates a candidate Hide My Email address (not yet reserved).
func (s *HideMyEmailService) Generate(ctx context.Context) (string, error) {
	body, err := doServiceRequest(ctx, s.authClient, http.MethodPost, s.rootURL+"/v1/hme/generate", map[string]any{}, "application/json")
	if err != nil {
		return "", err
	}
	var resp struct {
		Result struct {
			HME string `json:"hme"`
		} `json:"result"`
	}
	if err := json.Unmarshal(body, &resp); err != nil || resp.Result.HME == "" {
		return "", apperr.Server("invalid JSON response from /v1/hme/generate", 200)
	}
	return resp.Result.HME, nil
}

// Reserve activates a generated Hide My Email address with a label and note.
func (s *HideMyEmailService) Reserve(ctx context.Context, email, label, note string) (*HideMyEmailAlias, error) {
	if note == "" {
		note = "Generated"
	}
	payload := map[string]any{
		"hme":   email,
		"label": label,
		"note":  note,
	}
	body, err := doServiceRequest(ctx, s.authClient, http.MethodPost, s.rootURL+"/v1/hme/reserve", payload, "application/json")
	if err != nil {
		return nil, err
	}
	var resp struct {
		Result struct {
			HME HideMyEmailAlias `json:"hme"`
		} `json:"result"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, apperr.Server("invalid JSON response from /v1/hme/reserve", 200)
	}
	return &resp.Result.HME, nil
}

// Deactivate disables forwarding for an alias.
func (s *HideMyEmailService) Deactivate(ctx context.Context, anonymousID string) error {
	_, err := doServiceRequest(ctx, s.authClient, http.MethodPost, s.rootURL+"/v1/hme/deactivate", map[string]string{"anonymousId": anonymousID}, "application/json")
	return err
}

// Reactivate re-enables forwarding for an alias.
func (s *HideMyEmailService) Reactivate(ctx context.Context, anonymousID string) error {
	_, err := doServiceRequest(ctx, s.authClient, http.MethodPost, s.rootURL+"/v1/hme/reactivate", map[string]string{"anonymousId": anonymousID}, "application/json")
	return err
}

// Delete permanently deletes an alias.
func (s *HideMyEmailService) Delete(ctx context.Context, anonymousID string) error {
	_, err := doServiceRequest(ctx, s.authClient, http.MethodPost, s.rootURL+"/v1/hme/delete", map[string]string{"anonymousId": anonymousID}, "application/json")
	return err
}
