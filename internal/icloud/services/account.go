package services

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/s8a-uk/icloud-cli/internal/apperr"
	"github.com/s8a-uk/icloud-cli/internal/icloud/auth"
)

// AccountDevice represents a paired device from /setup/web/device/getDevices.
type AccountDevice struct {
	SerialNumber     string `json:"serialNumber,omitempty"`
	UDID             string `json:"udid,omitempty"`
	Name             string `json:"name"`
	Model            string `json:"model,omitempty"`
	ModelDisplayName string `json:"modelDisplayName,omitempty"`
	OSVersion        string `json:"osVersion,omitempty"`
}

// FamilyMember represents a member from /setup/web/family/getFamilyDetails.
type FamilyMember struct {
	DSID                      string `json:"dsid,omitempty"`
	FamilyID                  string `json:"familyId,omitempty"`
	AppleID                   string `json:"appleId,omitempty"`
	AppleIDForPurchases       string `json:"appleIdForPurchases,omitempty"`
	OriginalInvitationEmail   string `json:"originalInvitationEmail,omitempty"`
	FullName                  string `json:"fullName,omitempty"`
	FirstName                 string `json:"firstName,omitempty"`
	LastName                  string `json:"lastName,omitempty"`
	AgeClassification         string `json:"ageClassification,omitempty"`
	IsOrganizer               bool   `json:"isOrganizer,omitempty"`
	HasParentalPrivileges     bool   `json:"hasParentalPrivileges,omitempty"`
	HasScreenTimeEnabled      bool   `json:"hasScreenTimeEnabled,omitempty"`
	HasAskToBuyEnabled        bool   `json:"hasAskToBuyEnabled,omitempty"`
	HasSharePurchasesEnabled  bool   `json:"hasSharePurchasesEnabled,omitempty"`
	HasShareMyLocationEnabled bool   `json:"hasShareMyLocationEnabled,omitempty"`
}

// StorageCategory represents one storage breakdown bucket.
type StorageCategory struct {
	Key          string `json:"mediaKey"`
	Label        string `json:"displayLabel"`
	UsageInBytes int64  `json:"usageInBytes"`
}

// StorageUsage holds iCloud storage quota and per-category breakdown.
type StorageUsage struct {
	TotalBytes      int64             `json:"total_bytes"`
	UsedBytes       int64             `json:"used_bytes"`
	AvailableBytes  int64             `json:"available_bytes"`
	UsedPercent     float64           `json:"used_percent"`
	QuotaOver       bool              `json:"quota_over"`
	QuotaAlmostFull bool              `json:"quota_almost_full"`
	QuotaPaid       bool              `json:"quota_paid"`
	Categories      []StorageCategory `json:"categories,omitempty"`
}

// AccountService wraps Apple's account, device, family, storage, and plan endpoints.
type AccountService struct {
	authClient *auth.Client
	rootURL    string
	gatewayURL string
}

// NewAccountService creates an AccountService using the resolved "account" webservice URL.
func NewAccountService(authClient *auth.Client) (*AccountService, error) {
	ws, ok := authClient.Data.Webservices["account"]
	if !ok || ws.URL == "" {
		return nil, apperr.NotFound("webservice_unavailable", "account webservice URL is not available in session").
			WithHint("run: icloud auth status --check")
	}
	gw := "https://gatewayws.icloud.com"
	if strings.Contains(authClient.Endpoints.Home, ".icloud.com.cn") {
		gw = "https://gatewayws.icloud.com.cn"
	}
	return &AccountService{
		authClient: authClient,
		rootURL:    strings.TrimRight(ws.URL, "/"),
		gatewayURL: gw,
	}, nil
}

// Devices returns the account's paired devices.
func (s *AccountService) Devices(ctx context.Context) ([]AccountDevice, error) {
	body, err := doServiceRequest(ctx, s.authClient, http.MethodGet, s.rootURL+"/setup/web/device/getDevices", nil, "")
	if err != nil {
		return nil, err
	}
	var out struct {
		Devices []AccountDevice `json:"devices"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, apperr.Server("invalid JSON response from getDevices", 200)
	}
	return out.Devices, nil
}

// Family returns the account's family members.
func (s *AccountService) Family(ctx context.Context) ([]FamilyMember, error) {
	body, err := doServiceRequest(ctx, s.authClient, http.MethodGet, s.rootURL+"/setup/web/family/getFamilyDetails", nil, "")
	if err != nil {
		return nil, err
	}
	var out struct {
		FamilyMembers []FamilyMember `json:"familyMembers"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, apperr.Server("invalid JSON response from getFamilyDetails", 200)
	}
	return out.FamilyMembers, nil
}

// Storage returns iCloud storage usage and quota details.
func (s *AccountService) Storage(ctx context.Context) (*StorageUsage, error) {
	body, err := doServiceRequest(ctx, s.authClient, http.MethodPost, s.rootURL+"/setup/ws/1/storageUsageInfo", nil, "")
	if err != nil {
		return nil, err
	}
	var raw struct {
		StorageUsageInfo struct {
			TotalStorageInBytes int64 `json:"totalStorageInBytes"`
			UsedStorageInBytes  int64 `json:"usedStorageInBytes"`
		} `json:"storageUsageInfo"`
		QuotaStatus struct {
			OverQuota  bool `json:"overQuota"`
			AlmostFull bool `json:"almostFull"`
			PaidQuota  bool `json:"paidQuota"`
		} `json:"quotaStatus"`
		StorageUsageByMedia []StorageCategory `json:"storageUsageByMedia"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, apperr.Server("invalid JSON response from storageUsageInfo", 200)
	}

	total := raw.StorageUsageInfo.TotalStorageInBytes
	used := raw.StorageUsageInfo.UsedStorageInBytes
	avail := total - used
	if avail < 0 {
		avail = 0
	}
	var pct float64
	if total > 0 {
		pct = float64(used) * 100.0 / float64(total)
	}
	return &StorageUsage{
		TotalBytes:      total,
		UsedBytes:       used,
		AvailableBytes:  avail,
		UsedPercent:     pct,
		QuotaOver:       raw.QuotaStatus.OverQuota,
		QuotaAlmostFull: raw.QuotaStatus.AlmostFull,
		QuotaPaid:       raw.QuotaStatus.PaidQuota,
		Categories:      raw.StorageUsageByMedia,
	}, nil
}

// SummaryPlan returns the account's iCloud storage subscription plan summary from gatewayws.
func (s *AccountService) SummaryPlan(ctx context.Context) (map[string]any, error) {
	dsid := s.authClient.Data.DSID
	if dsid == "" {
		return nil, apperr.Auth("missing_dsid", "account DSID is not available in session", 0)
	}
	u := fmt.Sprintf("%s/acsegateway/v3/accounts/%s/subscriptions/features/cloud.storage/plan-summary", s.gatewayURL, dsid)
	body, err := doServiceRequest(ctx, s.authClient, http.MethodGet, u, nil, "")
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, apperr.Server("invalid JSON response from plan-summary", 200)
	}
	return out, nil
}
