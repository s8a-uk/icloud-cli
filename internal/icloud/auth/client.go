package auth

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/s8a-uk/icloud-cli/internal/apperr"
	"github.com/s8a-uk/icloud-cli/internal/config"
	"github.com/s8a-uk/icloud-cli/internal/icloud/cookiejar"
	"github.com/s8a-uk/icloud-cli/internal/icloud/srp"
	"github.com/s8a-uk/icloud-cli/internal/session"
)

// Public client ID that icloud.com sends for every user; not a secret.
const appleWidgetKey = "d39ba9916b7251055b22c7f910e2ea796ee65e98b2ddecea8f5dde8d9d1a815d" // gitleaks:allow

// Endpoints groups the Apple authentication and setup base URLs.
type Endpoints struct {
	IDMSA string
	Auth  string
	Home  string
	Setup string
}

// DefaultEndpoints returns standard or China mainland Apple endpoints.
func DefaultEndpoints(chinaMainland bool) Endpoints {
	suffix := ""
	if chinaMainland {
		suffix = ".cn"
	}
	return Endpoints{
		IDMSA: "https://idmsa.apple.com",
		Auth:  "https://idmsa.apple.com/appleauth/auth",
		Home:  "https://www.icloud.com" + suffix,
		Setup: "https://setup.icloud.com" + suffix + "/setup/ws/1",
	}
}

// Client handles Apple SRP authentication, 2FA, /validate, and /2sv/trust renewal.
type Client struct {
	HTTP      *http.Client
	Endpoints Endpoints
	Data      *session.Data
	Jar       *cookiejar.Jar
	Now       func() time.Time
}

// NewClient constructs an auth Client bound to the given session Data and Jar.
func NewClient(data *session.Data, jar *cookiejar.Jar, timeout time.Duration, endpoints Endpoints) *Client {
	if timeout <= 0 {
		timeout = config.DefaultTimeout
	}
	return &Client{
		HTTP: &http.Client{
			Jar:     jar,
			Timeout: timeout,
		},
		Endpoints: endpoints,
		Data:      data,
		Jar:       jar,
		Now:       time.Now,
	}
}

// TransferHTTP returns a client for file bodies (downloads/uploads). It drops the overall
// --timeout, which would cut off large files, and applies it to waiting for response headers.
// shortcut: a body that stalls mid-transfer waits for Ctrl-C or TCP keepalive; add an idle-read timeout if that bites.
func (c *Client) TransferHTTP() *http.Client {
	hc := *c.HTTP
	tr, ok := hc.Transport.(*http.Transport)
	if hc.Transport == nil {
		tr, ok = http.DefaultTransport.(*http.Transport)
	}
	if ok {
		tr = tr.Clone()
		tr.ResponseHeaderTimeout = c.HTTP.Timeout
		hc.Transport = tr
	}
	hc.Timeout = 0
	return &hc
}

// ValidateResult holds the parsed response from /setup/ws/1/validate.
type ValidateResult struct {
	Trusted       bool
	ChallengeReq  bool
	AccountName   string
	FullName      string
	Webservices   map[string]session.WebserviceEndpoint
	OneFactorApps []string
}

// Validate checks the cached session against Apple's /setup/ws/1/validate endpoint.
// On 5xx or network failure it leaves the cached session untouched.
func (c *Client) Validate(ctx context.Context) (*ValidateResult, error) {
	beforeDeadline, _, hadDeadline := c.Jar.TrustDeadline()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.Endpoints.Setup+"/validate", strings.NewReader("null"))
	if err != nil {
		return nil, apperr.Internal(err)
	}
	c.applySetupHeaders(req)

	resp, body, err := c.do(req)
	if err != nil {
		return nil, err
	}

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == 421 {
		if hadDeadline && beforeDeadline.After(c.now()) {
			return nil, apperr.Auth(
				"session_revoked_before_expiry",
				fmt.Sprintf("session rejected by Apple (HTTP %d) before local trust deadline (%s)", resp.StatusCode, beforeDeadline.UTC().Format(time.RFC3339)),
				resp.StatusCode,
			).WithHint("run: icloud auth login --force")
		}
		return nil, apperr.Auth("session_expired", fmt.Sprintf("iCloud session expired (HTTP %d)", resp.StatusCode), resp.StatusCode).
			WithHint("run: icloud auth login")
	}
	if err := mapHTTPStatus(resp.StatusCode, body); err != nil {
		return nil, err
	}

	var payload struct {
		DSInfo struct {
			DSID     string `json:"dsid"`
			AppleID  string `json:"appleId"`
			FullName string `json:"fullName"`
		} `json:"dsInfo"`
		HSATrustedBrowser    bool                                  `json:"hsaTrustedBrowser"`
		HSAChallengeRequired bool                                  `json:"hsaChallengeRequired"`
		Webservices          map[string]session.WebserviceEndpoint `json:"webservices"`
		Apps                 map[string]struct {
			CanLaunchWithOneFactor bool `json:"canLaunchWithOneFactor"`
		} `json:"apps"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, apperr.Server("invalid JSON response from /validate", resp.StatusCode)
	}

	c.Data.LastValidatedAt = c.now().UTC()
	if payload.DSInfo.DSID != "" {
		c.Data.DSID = payload.DSInfo.DSID
	}
	if len(payload.Webservices) > 0 {
		c.Data.Webservices = payload.Webservices
	}

	var oneFactor []string
	for k, v := range payload.Apps {
		if v.CanLaunchWithOneFactor {
			oneFactor = append(oneFactor, k)
		}
	}

	return &ValidateResult{
		Trusted:       payload.HSATrustedBrowser && !payload.HSAChallengeRequired,
		ChallengeReq:  payload.HSAChallengeRequired,
		AccountName:   payload.DSInfo.AppleID,
		FullName:      payload.DSInfo.FullName,
		Webservices:   payload.Webservices,
		OneFactorApps: oneFactor,
	}, nil
}

// LoginOptions configures SRP login behavior.
type LoginOptions struct {
	Force bool // forget DES... and trust_token to force fresh 2FA
}

// LoginResult describes the outcome of Login.
type LoginResult struct {
	Authenticated bool
	Requires2FA   bool
}

// Login performs Apple SRP-6a authentication.
// If 2FA is required (HTTP 409), it returns Requires2FA=true without automatically sending a 2FA code.
func (c *Client) Login(ctx context.Context, password config.Secret, opts LoginOptions) (*LoginResult, error) {
	if password.IsEmpty() {
		return nil, apperr.Usage("missing_password", "password is required for login")
	}

	if opts.Force {
		c.Jar.ForgetSigninTrust()
		c.Data.TrustToken = ""
	}

	// Step 1: authorize/signin bootstrap
	q := url.Values{
		"frame_id":      {c.Data.ClientID},
		"skVersion":     {"7"},
		"iframeid":      {c.Data.ClientID},
		"client_id":     {appleWidgetKey},
		"response_type": {"code"},
		"redirect_uri":  {c.Endpoints.Home},
		"response_mode": {"web_message"},
		"state":         {c.Data.ClientID},
		"authVersion":   {"latest"},
	}
	bootReq, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Endpoints.Auth+"/authorize/signin?"+q.Encode(), nil)
	if err != nil {
		return nil, apperr.Internal(err)
	}
	c.applyAuthHeaders(bootReq)
	bootResp, bootBody, err := c.do(bootReq)
	if err != nil {
		return nil, err
	}
	if err := mapHTTPStatus(bootResp.StatusCode, bootBody); err != nil {
		return nil, err
	}

	// Step 2: SRP init
	srpClient, err := srp.NewClient(c.Data.AccountName)
	if err != nil {
		return nil, apperr.Internal(err)
	}
	initPayload := map[string]any{
		"a":           base64.StdEncoding.EncodeToString(srpClient.PublicA()),
		"accountName": c.Data.AccountName,
		"protocols":   []string{string(srp.ProtocolS2K), string(srp.ProtocolS2KFO)},
	}
	initResp, initBody, err := c.postJSON(ctx, c.Endpoints.Auth+"/signin/init", initPayload, true)
	if err != nil {
		return nil, err
	}
	if err := mapHTTPStatus(initResp.StatusCode, initBody); err != nil {
		return nil, err
	}

	var initOut struct {
		Salt      string `json:"salt"`
		B         string `json:"b"`
		Iteration int    `json:"iteration"`
		Protocol  string `json:"protocol"`
		C         string `json:"c"`
	}
	if err := json.Unmarshal(initBody, &initOut); err != nil {
		return nil, apperr.Server("invalid JSON response from /signin/init", initResp.StatusCode)
	}

	salt, err := base64.StdEncoding.DecodeString(initOut.Salt)
	if err != nil {
		return nil, apperr.Server("invalid salt from /signin/init", initResp.StatusCode)
	}
	serverB, err := base64.StdEncoding.DecodeString(initOut.B)
	if err != nil {
		return nil, apperr.Server("invalid server key B from /signin/init", initResp.StatusCode)
	}

	m1, m2, err := srpClient.ProcessChallenge(password.Reveal(), salt, serverB, initOut.Iteration, srp.Protocol(initOut.Protocol))
	if err != nil {
		return nil, apperr.Auth("srp_failed", err.Error(), 0)
	}

	// Step 3: SRP complete
	trustTokens := []string{}
	if c.Data.TrustToken != "" {
		trustTokens = []string{c.Data.TrustToken}
	}
	completePayload := map[string]any{
		"accountName": c.Data.AccountName,
		"c":           initOut.C,
		"m1":          base64.StdEncoding.EncodeToString(m1),
		"m2":          base64.StdEncoding.EncodeToString(m2),
		"rememberMe":  true,
		"trustTokens": trustTokens,
	}

	completeURL := c.Endpoints.Auth + "/signin/complete?isRememberMeEnabled=true"
	compResp, compBody, err := c.postJSON(ctx, completeURL, completePayload, true)
	if err != nil {
		return nil, err
	}

	if compResp.StatusCode == http.StatusConflict {
		// 409: 2FA required. Do NOT automatically send a 2FA code here.
		return &LoginResult{Authenticated: false, Requires2FA: true}, nil
	}
	if compResp.StatusCode == http.StatusPreconditionFailed {
		return nil, apperr.Rejected("repair_required", "Apple ID requires account repair or terms acceptance in a browser", compResp.StatusCode)
	}
	if compResp.StatusCode == http.StatusForbidden || compResp.StatusCode == http.StatusUnauthorized {
		return nil, apperr.Auth("invalid_credentials", "invalid Apple ID or password", compResp.StatusCode)
	}
	if err := mapHTTPStatus(compResp.StatusCode, compBody); err != nil {
		return nil, err
	}

	// Step 4: accountLogin
	if err := c.AccountLogin(ctx); err != nil {
		return nil, err
	}
	return &LoginResult{Authenticated: true, Requires2FA: false}, nil
}

// Request2FA explicitly triggers a 2FA code delivery via trusted device or SMS.
func (c *Client) Request2FA(ctx context.Context, method string, phoneID int) error {
	if c.Data.SessionID == "" || c.Data.SCNT == "" {
		return apperr.Auth("missing_2fa_session", "no active 2FA session found; run 'icloud auth login' first", 0)
	}
	switch method {
	case "", "trusted":
		req, err := http.NewRequestWithContext(ctx, http.MethodPut, c.Endpoints.Auth+"/verify/trusteddevice/securitycode", strings.NewReader("{}"))
		if err != nil {
			return apperr.Internal(err)
		}
		c.applyAuthHeaders(req)
		resp, body, err := c.do(req)
		if err != nil {
			return err
		}
		if resp.StatusCode == http.StatusAccepted || resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusNoContent {
			return nil
		}
		return mapHTTPStatus(resp.StatusCode, body)

	case "sms":
		if phoneID <= 0 {
			phoneID = 1
		}
		payload := map[string]any{
			"phoneNumber": map[string]int{"id": phoneID},
			"mode":        "sms",
		}
		b, _ := json.Marshal(payload)
		req, err := http.NewRequestWithContext(ctx, http.MethodPut, c.Endpoints.Auth+"/verify/phone", bytes.NewReader(b))
		if err != nil {
			return apperr.Internal(err)
		}
		c.applyAuthHeaders(req)
		resp, body, err := c.do(req)
		if err != nil {
			return err
		}
		if resp.StatusCode == http.StatusAccepted || resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusNoContent {
			return nil
		}
		return mapHTTPStatus(resp.StatusCode, body)

	default:
		return apperr.Usage("invalid_2fa_method", fmt.Sprintf("unsupported 2FA method %q (use trusted or sms)", method))
	}
}

// Verify2FA submits a 6-digit security code and establishes a trusted session.
// On wrong code it returns an auth error without re-requesting a new code.
func (c *Client) Verify2FA(ctx context.Context, code, method string, phoneID int) error {
	if c.Data.SessionID == "" || c.Data.SCNT == "" {
		return apperr.Auth("missing_2fa_session", "no active 2FA session found; run 'icloud auth login' first", 0)
	}

	var endpoint string
	var payload map[string]any
	switch method {
	case "", "trusted":
		endpoint = c.Endpoints.Auth + "/verify/trusteddevice/securitycode"
		payload = map[string]any{
			"securityCode": map[string]string{"code": code},
		}
	case "sms":
		if phoneID <= 0 {
			phoneID = 1
		}
		endpoint = c.Endpoints.Auth + "/verify/phone/securitycode"
		payload = map[string]any{
			"phoneNumber":  map[string]int{"id": phoneID},
			"securityCode": map[string]string{"code": code},
			"mode":         "sms",
		}
	default:
		return apperr.Usage("invalid_2fa_method", fmt.Sprintf("unsupported 2FA method %q", method))
	}

	resp, body, err := c.postJSON(ctx, endpoint, payload, true)
	if err != nil {
		return err
	}
	if resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return apperr.Auth("invalid_2fa_code", "2FA security code was rejected by Apple", resp.StatusCode)
	}
	// Apple sometimes returns 200, 204, or (for SMS) 409/412 when accepting the code.
	if resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests {
		return mapHTTPStatus(resp.StatusCode, body)
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent && !(method == "sms" && (resp.StatusCode == http.StatusConflict || resp.StatusCode == http.StatusPreconditionFailed)) {
		return mapHTTPStatus(resp.StatusCode, body)
	}

	return c.TrustSession(ctx)
}

// TrustSession calls GET {auth}/2sv/trust and refreshes the iCloud session via /accountLogin.
// This reissues the 30-day DES... signin trust cookie and trust_token.
func (c *Client) TrustSession(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Endpoints.Auth+"/2sv/trust", nil)
	if err != nil {
		return apperr.Internal(err)
	}
	c.applyAuthHeaders(req)

	resp, body, err := c.do(req)
	if err != nil {
		return err
	}
	if resp.StatusCode == http.StatusConflict || resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return apperr.Auth("trust_session_rejected", fmt.Sprintf("Apple rejected /2sv/trust (HTTP %d); full re-authentication required", resp.StatusCode), resp.StatusCode).
			WithHint("run: icloud auth login --force")
	}
	if err := mapHTTPStatus(resp.StatusCode, body); err != nil {
		return err
	}

	if err := c.AccountLogin(ctx); err != nil {
		return err
	}
	c.Data.LastTrustedAt = c.now().UTC()
	return nil
}

// AccountLogin exchanges session_token (+ trust_token) at /setup/ws/1/accountLogin.
func (c *Client) AccountLogin(ctx context.Context) error {
	payload := map[string]any{
		"accountCountryCode": c.Data.AccountCountry,
		"dsWebAuthToken":     c.Data.SessionToken,
		"extended_login":     true,
		"trustToken":         c.Data.TrustToken,
	}
	resp, body, err := c.postJSON(ctx, c.Endpoints.Setup+"/accountLogin", payload, false)
	if err != nil {
		return err
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == 421 {
		return apperr.Auth("account_login_rejected", fmt.Sprintf("/accountLogin rejected (HTTP %d)", resp.StatusCode), resp.StatusCode)
	}
	if err := mapHTTPStatus(resp.StatusCode, body); err != nil {
		return err
	}

	var out struct {
		DSInfo struct {
			DSID string `json:"dsid"`
		} `json:"dsInfo"`
		Webservices map[string]session.WebserviceEndpoint `json:"webservices"`
	}
	if err := json.Unmarshal(body, &out); err == nil {
		if out.DSInfo.DSID != "" {
			c.Data.DSID = out.DSInfo.DSID
		}
		if len(out.Webservices) > 0 {
			c.Data.Webservices = out.Webservices
		}
	}
	c.Data.LastValidatedAt = c.now().UTC()
	return nil
}

// OneFactorLogin performs Apple's one-factor credential login for eligible apps (e.g. "find").
func (c *Client) OneFactorLogin(ctx context.Context, appName string, password config.Secret) error {
	if password.IsEmpty() {
		return apperr.Usage("missing_password", "password is required for one-factor authentication")
	}
	payload := map[string]any{
		"appName":  appName,
		"apple_id": c.Data.AccountName,
		"password": password.Reveal(),
	}
	resp, body, err := c.postJSON(ctx, c.Endpoints.Setup+"/accountLogin", payload, false)
	if err != nil {
		return err
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden || resp.StatusCode == 421 {
		return apperr.Auth("invalid_credentials", fmt.Sprintf("one-factor login rejected (HTTP %d)", resp.StatusCode), resp.StatusCode)
	}
	if err := mapHTTPStatus(resp.StatusCode, body); err != nil {
		return err
	}
	var out struct {
		DSInfo struct {
			DSID string `json:"dsid"`
		} `json:"dsInfo"`
		Webservices map[string]session.WebserviceEndpoint `json:"webservices"`
	}
	if err := json.Unmarshal(body, &out); err == nil {
		if out.DSInfo.DSID != "" {
			c.Data.DSID = out.DSInfo.DSID
		}
		if len(out.Webservices) > 0 {
			c.Data.Webservices = out.Webservices
		}
	}
	c.Data.LastValidatedAt = c.now().UTC()
	return nil
}

// RenewOptions controls `icloud auth renew`.
type RenewOptions struct {
	Within       time.Duration
	Force        bool
	ValidateOnly bool
}

// RenewResult reports the outcome of `icloud auth renew`.
type RenewResult struct {
	Account              string     `json:"account"`
	Action               string     `json:"action"` // "validated" | "skipped" | "renewed"
	BeforeTrustDeadline  *time.Time `json:"before_trust_deadline,omitempty"`
	AfterTrustDeadline   *time.Time `json:"after_trust_deadline,omitempty"`
	TrustDeadlineSource  string     `json:"trust_deadline_source,omitempty"`
	TrustTokenChanged    bool       `json:"trust_token_changed"`
	TrustTokenSHA256Pref string     `json:"trust_token_sha256_prefix,omitempty"`
}

// Renew validates the session and proactively calls TrustSession when trust_deadline
// is within opts.Within (default 14 days) or when opts.Force is true.
// Apple may accept /2sv/trust without reissuing DES..., so an unchanged deadline is an error (trust_not_extended).
func (c *Client) Renew(ctx context.Context, opts RenewOptions) (*RenewResult, error) {
	if opts.Within <= 0 {
		opts.Within = 14 * 24 * time.Hour
	}

	beforeTokenPrefix := c.Data.TrustTokenPrefix12()
	var beforePtr *time.Time
	if bd, _, ok := c.Jar.TrustDeadline(); ok {
		t := bd.UTC().Truncate(time.Second)
		beforePtr = &t
	}

	valRes, err := c.Validate(ctx)
	if err != nil {
		return nil, err
	}
	if !valRes.Trusted && !opts.ValidateOnly {
		return nil, apperr.Auth("untrusted_session", "session is not trusted; re-authentication required", 0).
			WithHint("run: icloud auth login --force")
	}

	res := &RenewResult{
		Account:              c.Data.AccountName,
		BeforeTrustDeadline:  beforePtr,
		TrustTokenSHA256Pref: c.Data.TrustTokenPrefix12(),
	}

	if opts.ValidateOnly {
		res.Action = "validated"
		if ad, src, ok := c.Jar.TrustDeadline(); ok {
			t := ad.UTC().Truncate(time.Second)
			res.AfterTrustDeadline = &t
			res.TrustDeadlineSource = src
		}
		return res, nil
	}

	if !c.Jar.SigninTrustStatus().Present {
		return nil, apperr.Auth("signin_trust_missing", "the DES... sign-in trust cookie is missing or expired; 2FA is required", 0).
			WithHint("run: icloud auth login --force")
	}

	deadline, source, hasDeadline := c.Jar.TrustDeadline()
	if !opts.Force && hasDeadline && deadline.Sub(c.now()) >= opts.Within {
		t := deadline.UTC().Truncate(time.Second)
		res.Action = "skipped"
		res.AfterTrustDeadline = &t
		res.TrustDeadlineSource = source
		return res, nil
	}

	if err := c.TrustSession(ctx); err != nil {
		return nil, err
	}

	after, afterSource, ok := c.Jar.TrustDeadline()
	if !ok || (hasDeadline && !after.After(deadline)) {
		msg := "Apple accepted the renewal but did not extend the trust deadline"
		if ok {
			msg += fmt.Sprintf(" (%s, still %s)", afterSource, after.UTC().Format(time.RFC3339))
		}
		return nil, apperr.Auth("trust_not_extended", msg+"; 2FA is required before it expires", 0).
			WithHint("run: icloud auth login --force")
	}

	afterPrefix := c.Data.TrustTokenPrefix12()
	res.Action = "renewed"
	res.TrustTokenSHA256Pref = afterPrefix
	res.TrustTokenChanged = beforeTokenPrefix != afterPrefix
	t := after.UTC().Truncate(time.Second)
	res.AfterTrustDeadline = &t
	res.TrustDeadlineSource = afterSource
	return res, nil
}

func (c *Client) postJSON(ctx context.Context, targetURL string, payload any, useAuthHeaders bool) (*http.Response, []byte, error) {
	b, err := json.Marshal(payload)
	if err != nil {
		return nil, nil, apperr.Internal(err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(b))
	if err != nil {
		return nil, nil, apperr.Internal(err)
	}
	if useAuthHeaders {
		c.applyAuthHeaders(req)
	} else {
		c.applySetupHeaders(req)
		req.Header.Set("Content-Type", "application/json")
	}
	return c.do(req)
}

func (c *Client) do(req *http.Request) (*http.Response, []byte, error) {
	resp, err := c.HTTP.Do(req)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return nil, nil, &apperr.Error{Code: "interrupted", Message: "request interrupted", ExitCode: apperr.ExitInterrupted, Err: err}
		}
		return nil, nil, apperr.Network("iCloud request failed", err)
	}
	defer resp.Body.Close()
	c.extractHeaders(resp.Header)

	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, nil, apperr.Network("failed to read iCloud response body", err)
	}
	return resp, body, nil
}

func (c *Client) extractHeaders(h http.Header) {
	setIfPresent := func(headerName string, dst *string) {
		if v := h.Get(headerName); v != "" {
			*dst = v
		}
	}
	setIfPresent("X-Apple-ID-Account-Country", &c.Data.AccountCountry)
	setIfPresent("X-Apple-ID-Session-Id", &c.Data.SessionID)
	setIfPresent("X-Apple-Auth-Attributes", &c.Data.AuthAttributes)
	setIfPresent("X-Apple-Session-Token", &c.Data.SessionToken)
	setIfPresent("X-Apple-TwoSV-Trust-Token", &c.Data.TrustToken)
	setIfPresent("X-Apple-TwoSV-Trust-Eligible", &c.Data.TrustEligible)
	setIfPresent("X-Apple-OAuth-Grant-Code", &c.Data.GrantCode)
	setIfPresent("X-Apple-I-Rscd", &c.Data.AppleRscd)
	setIfPresent("X-Apple-I-Ercd", &c.Data.AppleErcd)
	setIfPresent("scnt", &c.Data.SCNT)
}

func (c *Client) applyAuthHeaders(req *http.Request) {
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", c.Endpoints.IDMSA)
	req.Header.Set("Referer", c.Endpoints.IDMSA+"/")
	req.Header.Set("X-Apple-Widget-Key", appleWidgetKey)
	req.Header.Set("X-Apple-OAuth-Client-Id", appleWidgetKey)
	req.Header.Set("X-Apple-OAuth-Client-Type", "firstPartyAuth")
	req.Header.Set("X-Apple-OAuth-Redirect-URI", c.Endpoints.Home)
	req.Header.Set("X-Apple-OAuth-Require-Grant-Code", "true")
	req.Header.Set("X-Apple-OAuth-Response-Mode", "web_message")
	req.Header.Set("X-Apple-OAuth-Response-Type", "code")
	req.Header.Set("X-Apple-OAuth-State", c.Data.ClientID)
	req.Header.Set("X-Apple-Domain-Id", "39")
	req.Header.Set("X-Apple-Frame-Id", c.Data.ClientID)
	if c.Data.SessionID != "" {
		req.Header.Set("X-Apple-ID-Session-Id", c.Data.SessionID)
	}
	if c.Data.SCNT != "" {
		req.Header.Set("scnt", c.Data.SCNT)
	}
}

func (c *Client) applySetupHeaders(req *http.Request) {
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Origin", c.Endpoints.Home)
	req.Header.Set("Referer", c.Endpoints.Home+"/")
}

func (c *Client) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func mapHTTPStatus(status int, body []byte) error {
	if status >= 200 && status < 300 {
		return nil
	}
	if status == http.StatusTooManyRequests {
		return apperr.RateLimited("Apple rate limit exceeded (HTTP 429)", status)
	}
	if status >= 500 {
		return apperr.Server(fmt.Sprintf("Apple service error (HTTP %d)", status), status)
	}
	if status == http.StatusUnauthorized || status == 421 {
		return apperr.Auth(fmt.Sprintf("http_%d", status), fmt.Sprintf("authentication required (HTTP %d)", status), status)
	}
	if status == http.StatusForbidden {
		return apperr.Rejected("forbidden", "access forbidden by Apple (HTTP 403)", status)
	}
	detail := extractAppleErrorDetail(body)
	msg := fmt.Sprintf("Apple API rejected request (HTTP %d)", status)
	if detail != "" {
		msg = fmt.Sprintf("Apple API rejected request (HTTP %d): %s", status, detail)
	}
	return apperr.Rejected(fmt.Sprintf("http_%d", status), msg, status)
}

func extractAppleErrorDetail(body []byte) string {
	var parsed struct {
		ServiceErrors []struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"serviceErrors"`
		Error  string `json:"error"`
		Reason string `json:"reason"`
	}
	if json.Unmarshal(body, &parsed) != nil {
		return ""
	}
	if len(parsed.ServiceErrors) > 0 {
		se := parsed.ServiceErrors[0]
		if se.Code != "" && se.Message != "" {
			return se.Code + " " + se.Message
		}
		if se.Message != "" {
			return se.Message
		}
		return se.Code
	}
	if parsed.Error != "" {
		return parsed.Error
	}
	return parsed.Reason
}
