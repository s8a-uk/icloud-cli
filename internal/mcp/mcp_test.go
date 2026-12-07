package mcp_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/s8a-uk/icloud-cli/internal/icloud/auth"
	"github.com/s8a-uk/icloud-cli/internal/mcp"
)

func TestMCPStdioInitializeAndToolsList(t *testing.T) {
	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/list"}`,
	}, "\n") + "\n"

	var stdout bytes.Buffer
	srv := mcp.NewServer(mcp.ServerConfig{
		Stdin:    strings.NewReader(input),
		Stdout:   &stdout,
		Stderr:   io.Discard,
		StateDir: t.TempDir(),
		Account:  "alice@example.com",
		AuthWeb:  true,
	})
	if err := srv.Serve(context.Background()); err != nil {
		t.Fatalf("Serve: %v", err)
	}

	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("expected 3 JSON-RPC responses (notification has none), got %d:\n%s", len(lines), stdout.String())
	}

	var listResp struct {
		Result struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[2]), &listResp); err != nil {
		t.Fatalf("unmarshal tools/list: %v", err)
	}

	foundAuthStart := false
	for _, tool := range listResp.Result.Tools {
		if tool.Name == "icloud_auth_start" {
			foundAuthStart = true
		}
		if tool.Name == "icloud_drive_trash" || tool.Name == "icloud_devices_play_sound" {
			t.Fatalf("write tool %q must not be exposed without AllowWrite", tool.Name)
		}
	}
	if !foundAuthStart {
		t.Fatal("expected icloud_auth_start when AuthWeb=true")
	}
}

func TestMCPAuthWebOutOfBandFlow(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	serverB := make([]byte, 256)
	_, _ = rand.Read(serverB)
	serverB[0] |= 1
	salt := []byte("0123456789abcdef")

	var mockURL string
	appleMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/appleauth/auth/authorize/signin":
			w.WriteHeader(http.StatusOK)
		case "/appleauth/auth/signin/init":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"salt":      base64.StdEncoding.EncodeToString(salt),
				"b":         base64.StdEncoding.EncodeToString(serverB),
				"iteration": 1000,
				"protocol":  "s2k",
				"c":         "c1",
			})
		case "/appleauth/auth/signin/complete":
			w.Header().Set("X-Apple-ID-Session-Id", "sid-1")
			w.Header().Set("scnt", "scnt-1")
			w.WriteHeader(http.StatusConflict)
		case "/appleauth/auth/verify/trusteddevice/securitycode":
			if r.Method == http.MethodPut {
				w.WriteHeader(http.StatusAccepted)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		case "/appleauth/auth/2sv/trust":
			w.Header().Set("X-Apple-Session-Token", "st-ok")
			w.Header().Set("X-Apple-TwoSV-Trust-Token", "tt-ok")
			w.WriteHeader(http.StatusNoContent)
		case "/setup/ws/1/accountLogin":
			_, _ = w.Write([]byte(`{"dsInfo":{"dsid":"123"},"webservices":{"account":{"url":"` + mockURL + `"}}}`))
		case "/setup/ws/1/storageUsageInfo":
			_, _ = w.Write([]byte(`{"storageUsageInfo":{"totalStorageInBytes":1000,"usedStorageInBytes":250},"quotaStatus":{"paidQuota":false}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer appleMock.Close()
	mockURL = appleMock.URL

	stateDir := t.TempDir()
	eps := &auth.Endpoints{
		IDMSA: appleMock.URL,
		Auth:  appleMock.URL + "/appleauth/auth",
		Home:  appleMock.URL,
		Setup: appleMock.URL + "/setup/ws/1",
	}

	// Start WebAuthSession directly and drive full browser login -> 2FA -> done flow.
	sess, err := mcp.StartWebAuth(mcp.WebAuthConfig{
		StateDir:       stateDir,
		DefaultAccount: "alice@example.com",
		TTL:            2 * time.Minute,
		Endpoints:      eps,
		Now:            func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("StartWebAuth: %v", err)
	}
	defer sess.Close()

	// Wrong token -> 404
	u, _ := url.Parse(sess.URL())
	resp404, err := http.Get("http://" + u.Host + "/auth/wrong-token")
	if err != nil {
		t.Fatalf("GET wrong token: %v", err)
	}
	resp404.Body.Close()
	if resp404.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for wrong token, got %d", resp404.StatusCode)
	}

	// GET sign-in form -> verify security headers and extract CSRF token
	resp, err := http.Get(sess.URL())
	if err != nil {
		t.Fatalf("GET form: %v", err)
	}
	bodyBytes, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.Header.Get("Cache-Control") != "no-store" || resp.Header.Get("X-Frame-Options") != "DENY" {
		t.Fatalf("missing security headers: %v", resp.Header)
	}
	reCSRF := regexp.MustCompile(`name="csrf" value="([^"]+)"`)
	m := reCSRF.FindSubmatch(bodyBytes)
	if len(m) != 2 {
		t.Fatalf("CSRF token not found in form HTML")
	}
	csrf := string(m[1])

	// POST /login with bad CSRF -> 403
	badResp, err := http.PostForm(sess.URL()+"/login", url.Values{
		"csrf":     {"wrong"},
		"account":  {"alice@example.com"},
		"password": {"CANARY_WEB_PASS"},
	})
	if err != nil {
		t.Fatalf("POST bad CSRF: %v", err)
	}
	badResp.Body.Close()
	if badResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for bad CSRF, got %d", badResp.StatusCode)
	}

	// POST /login with valid CSRF -> 2FA page, must not leak password
	loginResp, err := http.PostForm(sess.URL()+"/login", url.Values{
		"csrf":     {csrf},
		"account":  {"alice@example.com"},
		"password": {"CANARY_WEB_PASS"},
	})
	if err != nil {
		t.Fatalf("POST login: %v", err)
	}
	loginHTML, _ := io.ReadAll(loginResp.Body)
	loginResp.Body.Close()
	if !strings.Contains(string(loginHTML), "Two-Factor Verification") {
		t.Fatalf("expected 2FA page, got:\n%s", string(loginHTML))
	}
	if strings.Contains(string(loginHTML), "CANARY_WEB_PASS") {
		t.Fatal("password leaked into HTML response")
	}

	// POST /2fa -> Signed in!
	tfaResp, err := http.PostForm(sess.URL()+"/2fa", url.Values{
		"csrf": {csrf},
		"code": {"123456"},
	})
	if err != nil {
		t.Fatalf("POST 2fa: %v", err)
	}
	tfaHTML, _ := io.ReadAll(tfaResp.Body)
	tfaResp.Body.Close()
	if !strings.Contains(string(tfaHTML), "Signed in to iCloud") {
		t.Fatalf("expected completion page, got:\n%s", string(tfaHTML))
	}

	// Now MCP tool call succeeds using the session saved by WebAuth!
	callInput := `{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"icloud_account_storage","arguments":{}}}` + "\n"
	var stdout bytes.Buffer
	srv := mcp.NewServer(mcp.ServerConfig{
		Stdin:     strings.NewReader(callInput),
		Stdout:    &stdout,
		Stderr:    io.Discard,
		StateDir:  stateDir,
		Account:   "alice@example.com",
		Endpoints: eps,
		Now:       func() time.Time { return now },
	})
	if err := srv.Serve(context.Background()); err != nil {
		t.Fatalf("Serve: %v", err)
	}
	if !strings.Contains(stdout.String(), `\"used_percent\": 25`) {
		t.Fatalf("expected storage tool to succeed after WebAuth, got:\n%s", stdout.String())
	}
}

func TestMCPAllowWriteExposesWriteTools(t *testing.T) {
	input := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}` + "\n"
	var stdout bytes.Buffer
	srv := mcp.NewServer(mcp.ServerConfig{
		Stdin:      strings.NewReader(input),
		Stdout:     &stdout,
		Stderr:     io.Discard,
		StateDir:   t.TempDir(),
		Account:    "alice@example.com",
		AllowWrite: true,
	})
	if err := srv.Serve(context.Background()); err != nil {
		t.Fatalf("Serve: %v", err)
	}
	if !strings.Contains(stdout.String(), `"icloud_drive_trash"`) {
		t.Fatalf("expected write tools with AllowWrite=true, got:\n%s", stdout.String())
	}
}
