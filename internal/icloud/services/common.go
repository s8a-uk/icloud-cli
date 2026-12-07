package services

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"

	"github.com/s8a-uk/icloud-cli/internal/apperr"
	"github.com/s8a-uk/icloud-cli/internal/icloud/auth"
)

const (
	// Values icloud.com itself sends (data-cw-private-build-number / -mastering-number on its <html>).
	clientBuildNumber     = "2642Build35"
	clientMasteringNumber = "2642Build35"
)

// appendServiceParams attaches standard iCloud query parameters (clientBuildNumber,
// clientMasteringNumber, clientId, dsid) without clobbering existing query params.
func appendServiceParams(rawURL string, authClient *auth.Client) (string, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", apperr.Internal(err)
	}
	q := u.Query()
	if q.Get("clientBuildNumber") == "" {
		q.Set("clientBuildNumber", clientBuildNumber)
	}
	if q.Get("clientMasteringNumber") == "" {
		q.Set("clientMasteringNumber", clientMasteringNumber)
	}
	if authClient != nil && authClient.Data != nil {
		if q.Get("clientId") == "" && authClient.Data.ClientID != "" {
			q.Set("clientId", authClient.Data.ClientID)
		}
		if q.Get("dsid") == "" && authClient.Data.DSID != "" {
			q.Set("dsid", authClient.Data.DSID)
		}
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func doServiceRequest(ctx context.Context, authClient *auth.Client, method, targetURL string, payload any, contentType string) ([]byte, error) {
	finalURL, err := appendServiceParams(targetURL, authClient)
	if err != nil {
		return nil, err
	}
	var bodyReader io.Reader
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return nil, apperr.Internal(err)
		}
		bodyReader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, finalURL, bodyReader)
	if err != nil {
		return nil, apperr.Internal(err)
	}
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		if contentType == "" {
			contentType = "application/json"
		}
		req.Header.Set("Content-Type", contentType)
	}
	req.Header.Set("Origin", authClient.Endpoints.Home)
	req.Header.Set("Referer", authClient.Endpoints.Home+"/")

	resp, err := authClient.HTTP.Do(req)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return nil, &apperr.Error{Code: "interrupted", Message: "request interrupted", ExitCode: apperr.ExitInterrupted, Err: err}
		}
		return nil, apperr.Network("iCloud service request failed", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return nil, apperr.Network("failed to read iCloud service response", err)
	}
	if err := mapServiceStatus(resp.StatusCode); err != nil {
		return nil, err
	}
	return body, nil
}

func mapServiceStatus(status int) error {
	if status >= 200 && status < 300 {
		return nil
	}
	if status == http.StatusUnauthorized || status == 421 {
		return apperr.Auth("session_expired", fmt.Sprintf("iCloud session expired (HTTP %d)", status), status).
			WithHint("run: icloud auth renew or icloud auth login")
	}
	if status == http.StatusNotFound {
		return apperr.NotFound("not_found", "requested iCloud resource not found")
	}
	if status == http.StatusTooManyRequests {
		return apperr.RateLimited("iCloud rate limited (HTTP 429)", status)
	}
	if status >= 500 {
		return apperr.Server(fmt.Sprintf("iCloud service error (HTTP %d)", status), status)
	}
	return apperr.Rejected(fmt.Sprintf("http_%d", status), fmt.Sprintf("iCloud API rejected request (HTTP %d)", status), status)
}
