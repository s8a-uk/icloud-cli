package cloudkit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/s8a-uk/icloud-cli/internal/apperr"
	"github.com/s8a-uk/icloud-cli/internal/icloud/auth"
)

// RecordTimestamp holds CloudKit's created/modified metadata.
type RecordTimestamp struct {
	Timestamp int64  `json:"timestamp,omitempty"`
	UserID    string `json:"userRecordName,omitempty"`
}

// Record represents a generic CloudKit record.
type Record struct {
	RecordName      string                    `json:"recordName"`
	RecordType      string                    `json:"recordType"`
	RecordTag       string                    `json:"recordChangeTag,omitempty"`
	Created         *RecordTimestamp          `json:"created,omitempty"`
	Modified        *RecordTimestamp          `json:"modified,omitempty"`
	Fields          map[string]map[string]any `json:"fields,omitempty"`
	ServerErrorCode string                    `json:"serverErrorCode,omitempty"`
	Reason          string                    `json:"reason,omitempty"`
}

// StringField returns a string field value from a CloudKit record, or "".
func (r Record) StringField(name string) string {
	f, ok := r.Fields[name]
	if !ok {
		return ""
	}
	v, _ := f["value"].(string)
	return v
}

// IntField returns an int64 field value from a CloudKit record, or 0.
func (r Record) IntField(name string) int64 {
	f, ok := r.Fields[name]
	if !ok {
		return 0
	}
	switch v := f["value"].(type) {
	case float64:
		return int64(v)
	case int64:
		return v
	default:
		return 0
	}
}

// FloatField returns a float64 field value from a CloudKit record, or 0.
func (r Record) FloatField(name string) float64 {
	f, ok := r.Fields[name]
	if !ok {
		return 0
	}
	switch v := f["value"].(type) {
	case float64:
		return v
	case int64:
		return float64(v)
	default:
		return 0
	}
}

// RefFieldName extracts recordName from a CloudKit REFERENCE field.
func (r Record) RefFieldName(name string) string {
	f, ok := r.Fields[name]
	if !ok {
		return ""
	}
	v, ok := f["value"].(map[string]any)
	if !ok {
		return ""
	}
	rn, _ := v["recordName"].(string)
	return rn
}

// AssetFieldURL extracts downloadURL from a CloudKit ASSETID field.
func (r Record) AssetFieldURL(name string) string {
	f, ok := r.Fields[name]
	if !ok {
		return ""
	}
	v, ok := f["value"].(map[string]any)
	if !ok {
		return ""
	}
	u, _ := v["downloadURL"].(string)
	return u
}

// AssetFieldSize extracts size from a CloudKit ASSETID field.
func (r Record) AssetFieldSize(name string) int64 {
	f, ok := r.Fields[name]
	if !ok {
		return 0
	}
	v, ok := f["value"].(map[string]any)
	if !ok {
		return 0
	}
	switch n := v["size"].(type) {
	case float64:
		return int64(n)
	case int64:
		return n
	default:
		return 0
	}
}

// Zone represents a CloudKit custom zone returned by /zones/list.
type Zone struct {
	ZoneID struct {
		ZoneName string `json:"zoneName"`
		Owner    string `json:"ownerRecordName,omitempty"`
	} `json:"zoneID"`
}

// Client talks to Apple's CloudKit database API (webservices.ckdatabasews).
type Client struct {
	authClient *auth.Client
	baseURL    string
}

// NewClient builds a CloudKit Client for a given container (e.g. "com.apple.photos.cloud") and database ("private").
func NewClient(authClient *auth.Client, container, database string) (*Client, error) {
	ws, ok := authClient.Data.Webservices["ckdatabasews"]
	if !ok || ws.URL == "" {
		return nil, apperr.NotFound("webservice_unavailable", "ckdatabasews webservice URL is not available in session").
			WithHint("run: icloud auth status --check")
	}
	root := strings.TrimRight(ws.URL, "/")
	base := fmt.Sprintf("%s/database/1/%s/production/%s", root, container, database)
	return &Client{
		authClient: authClient,
		baseURL:    base,
	}, nil
}

// ListZones calls GET /zones/list.
func (c *Client) ListZones(ctx context.Context) ([]Zone, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/zones/list", nil)
	if err != nil {
		return nil, apperr.Internal(err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Origin", c.authClient.Endpoints.Home)
	req.Header.Set("Referer", c.authClient.Endpoints.Home+"/")

	resp, err := c.authClient.HTTP.Do(req)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return nil, &apperr.Error{Code: "interrupted", Message: "CloudKit request interrupted", ExitCode: apperr.ExitInterrupted, Err: err}
		}
		return nil, apperr.Network("CloudKit request failed", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return nil, apperr.Network("failed to read CloudKit response", err)
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == 421 {
		return nil, apperr.Auth("session_expired", fmt.Sprintf("CloudKit session expired (HTTP %d)", resp.StatusCode), resp.StatusCode)
	}
	if resp.StatusCode >= 500 {
		return nil, apperr.Server(fmt.Sprintf("CloudKit service error (HTTP %d)", resp.StatusCode), resp.StatusCode)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := fmt.Sprintf("CloudKit rejected request (HTTP %d)", resp.StatusCode)
		var ckErr struct {
			Code   string `json:"serverErrorCode"`
			Reason string `json:"reason"`
		}
		if json.Unmarshal(body, &ckErr) == nil && (ckErr.Code != "" || ckErr.Reason != "") {
			msg = fmt.Sprintf("CloudKit rejected request (HTTP %d, %s): %s", resp.StatusCode, ckErr.Code, ckErr.Reason)
		}
		return nil, apperr.Rejected(fmt.Sprintf("http_%d", resp.StatusCode), msg, resp.StatusCode)
	}
	var out struct {
		Zones []Zone `json:"zones"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, apperr.Server("invalid JSON response from CloudKit /zones/list", 200)
	}
	return out.Zones, nil
}

// Lookup executes POST /records/lookup for one or more record names in a zone.
func (c *Client) Lookup(ctx context.Context, zoneName string, recordNames []string) ([]Record, error) {
	recs := make([]map[string]string, len(recordNames))
	for i, name := range recordNames {
		recs[i] = map[string]string{"recordName": name}
	}
	payload := map[string]any{
		"zoneID":  map[string]string{"zoneName": zoneName},
		"records": recs,
	}
	body, err := c.postJSON(ctx, "/records/lookup", payload)
	if err != nil {
		return nil, err
	}
	var resp struct {
		Records []Record `json:"records"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, apperr.Server("invalid JSON response from CloudKit /records/lookup", 200)
	}
	return resp.Records, nil
}

// Modify executes POST /records/modify with one or more CloudKit operations.
func (c *Client) Modify(ctx context.Context, zoneName string, operations []map[string]any) ([]Record, error) {
	payload := map[string]any{
		"zoneID": map[string]string{
			"zoneName": zoneName,
			"zoneType": "REGULAR_CUSTOM_ZONE",
		},
		"operations": operations,
	}
	body, err := c.postJSON(ctx, "/records/modify", payload)
	if err != nil {
		return nil, err
	}
	var resp struct {
		Records []Record `json:"records"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, apperr.Server("invalid JSON response from CloudKit /records/modify", 200)
	}
	for _, r := range resp.Records {
		if r.ServerErrorCode != "" {
			return nil, apperr.Rejected("cloudkit_"+strings.ToLower(r.ServerErrorCode),
				fmt.Sprintf("CloudKit modify failed (%s): %s", r.ServerErrorCode, r.Reason), 400)
		}
	}
	return resp.Records, nil
}

// QuerySpec defines a CloudKit /records/query request.
type QuerySpec struct {
	RecordType  string           `json:"recordType"`
	FilterBy    []map[string]any `json:"filterBy,omitempty"`
	SortBy      []map[string]any `json:"sortBy,omitempty"`
	DesiredKeys []string         `json:"-"`
}

// Query executes POST /records/query in the given zone.
func (c *Client) Query(ctx context.Context, zoneName, recordType string, limit int) ([]Record, error) {
	return c.QueryWithSpec(ctx, zoneName, QuerySpec{RecordType: recordType}, limit)
}

// QueryWithSpec executes POST /records/query with custom filters and sort order.
func (c *Client) QueryWithSpec(ctx context.Context, zoneName string, spec QuerySpec, limit int) ([]Record, error) {
	if limit <= 0 {
		limit = 50
	}
	payload := map[string]any{
		"zoneID":       map[string]string{"zoneName": zoneName},
		"resultsLimit": limit,
		"query":        spec,
	}
	if len(spec.DesiredKeys) > 0 {
		payload["desiredKeys"] = spec.DesiredKeys
	}
	body, err := c.postJSON(ctx, "/records/query", payload)
	if err != nil {
		return nil, err
	}
	var resp struct {
		Records []Record `json:"records"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, apperr.Server("invalid JSON response from CloudKit /records/query", 200)
	}
	if resp.Records == nil {
		return []Record{}, nil
	}
	return resp.Records, nil
}

// BatchIndexCount queries /internal/records/query/batch with HyperionIndexCountLookup
// to return the total item count for a Photos CloudKit index in a single request.
func (c *Client) BatchIndexCount(ctx context.Context, zoneName, indexCountID string) (int64, error) {
	payload := map[string]any{
		"batch": []map[string]any{
			{
				"resultsLimit": 1,
				"query": map[string]any{
					"recordType": "HyperionIndexCountLookup",
					"filterBy": map[string]any{
						"fieldName":  "indexCountID",
						"comparator": "IN",
						"fieldValue": map[string]any{
							"type":  "STRING_LIST",
							"value": []string{indexCountID},
						},
					},
				},
				"zoneWide": true,
				"zoneID":   map[string]string{"zoneName": zoneName},
			},
		},
	}
	body, err := c.postJSON(ctx, "/internal/records/query/batch", payload)
	if err != nil {
		return 0, err
	}
	var resp struct {
		Batch []struct {
			Records []Record `json:"records"`
		} `json:"batch"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return 0, apperr.Server("invalid JSON response from CloudKit /internal/records/query/batch", 200)
	}
	if len(resp.Batch) == 0 || len(resp.Batch[0].Records) == 0 {
		return 0, nil
	}
	return resp.Batch[0].Records[0].IntField("itemCount"), nil
}

// ZoneChanges executes POST /changes/zone for a custom zone and optional record types.
func (c *Client) ZoneChanges(ctx context.Context, zoneName string, desiredRecordTypes []string, limit int) ([]Record, error) {
	if limit <= 0 {
		limit = 50
	}
	zoneReq := map[string]any{
		"zoneID": map[string]string{
			"zoneName": zoneName,
			"zoneType": "REGULAR_CUSTOM_ZONE",
		},
		"reverse": false,
	}
	if len(desiredRecordTypes) > 0 {
		zoneReq["desiredRecordTypes"] = desiredRecordTypes
	}
	payload := map[string]any{
		"zones": []any{zoneReq},
	}
	body, err := c.postJSON(ctx, "/changes/zone", payload)
	if err != nil {
		return nil, err
	}
	var resp struct {
		Zones []struct {
			Records []Record `json:"records"`
		} `json:"zones"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, apperr.Server("invalid JSON response from CloudKit /changes/zone", 200)
	}
	out := make([]Record, 0)
	for _, z := range resp.Zones {
		for _, r := range z.Records {
			out = append(out, r)
			if len(out) >= limit {
				return out, nil
			}
		}
	}
	return out, nil
}

func (c *Client) postJSON(ctx context.Context, path string, payload any) ([]byte, error) {
	b, err := json.Marshal(payload)
	if err != nil {
		return nil, apperr.Internal(err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path+"?remapEnums=true&getCurrentSyncToken=true", bytes.NewReader(b))
	if err != nil {
		return nil, apperr.Internal(err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "text/plain")
	req.Header.Set("Origin", c.authClient.Endpoints.Home)
	req.Header.Set("Referer", c.authClient.Endpoints.Home+"/")

	resp, err := c.authClient.HTTP.Do(req)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return nil, &apperr.Error{Code: "interrupted", Message: "CloudKit request interrupted", ExitCode: apperr.ExitInterrupted, Err: err}
		}
		return nil, apperr.Network("CloudKit request failed", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return nil, apperr.Network("failed to read CloudKit response", err)
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == 421 {
		return nil, apperr.Auth("session_expired", fmt.Sprintf("CloudKit session expired (HTTP %d)", resp.StatusCode), resp.StatusCode)
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		return nil, apperr.RateLimited("CloudKit rate limited (HTTP 429)", resp.StatusCode)
	}
	if resp.StatusCode >= 500 {
		return nil, apperr.Server(fmt.Sprintf("CloudKit service error (HTTP %d)", resp.StatusCode), resp.StatusCode)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := fmt.Sprintf("CloudKit rejected request (HTTP %d)", resp.StatusCode)
		var ckErr struct {
			Code   string `json:"serverErrorCode"`
			Reason string `json:"reason"`
		}
		if json.Unmarshal(body, &ckErr) == nil && (ckErr.Code != "" || ckErr.Reason != "") {
			msg = fmt.Sprintf("CloudKit rejected request (HTTP %d, %s): %s", resp.StatusCode, ckErr.Code, ckErr.Reason)
		}
		return nil, apperr.Rejected(fmt.Sprintf("http_%d", resp.StatusCode), msg, resp.StatusCode)
	}
	return body, nil
}
