package app_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/s8a-uk/icloud-cli/internal/app"
	"github.com/s8a-uk/icloud-cli/internal/apperr"
	"github.com/s8a-uk/icloud-cli/internal/icloud/auth"
	"github.com/s8a-uk/icloud-cli/internal/icloud/cookiejar"
	"github.com/s8a-uk/icloud-cli/internal/session"
)

func seedSessionWithWS(t *testing.T, stateDir, account string, now time.Time, baseURL string) {
	t.Helper()
	store := session.NewStore(stateDir, account)
	jar := cookiejar.New()
	jar.SetNow(func() time.Time { return now })
	jar.Load([]cookiejar.Entry{
		{Name: "DES123456", Value: "des-v", Domain: "idmsa.apple.com", Path: "/", Expires: now.Add(30 * 24 * time.Hour)},
		{Name: "X-APPLE-WEBAUTH-HSA-TRUST", Value: "hsa-v", Domain: "icloud.com", Path: "/", Expires: now.Add(90 * 24 * time.Hour)},
	})
	data := &session.Data{
		AccountName:  account,
		SessionToken: "sess-tok",
		TrustToken:   "trust-tok",
		Webservices: map[string]session.WebserviceEndpoint{
			"findme":  {URL: baseURL, Status: "active"},
			"account": {URL: baseURL, Status: "active"},
		},
	}
	if err := store.Save(data, jar); err != nil {
		t.Fatalf("seedSessionWithWS: %v", err)
	}
}

func TestDevicesCommands(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	var playSoundCalls atomic.Int32
	var lostCalls atomic.Int32
	var force450 atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if force450.Load() {
			w.WriteHeader(450)
			return
		}
		switch r.URL.Path {
		case "/fmipservice/client/web/initClient", "/fmipservice/client/web/refreshClient":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"serverContext": {"clientId": "c1"},
				"content": [
					{
						"id": "dev-1",
						"name": "My iPhone",
						"modelDisplayName": "iPhone 16 Pro",
						"deviceStatus": "200",
						"batteryLevel": 0.85,
						"batteryStatus": "NotCharging",
						"location": {"latitude": 35.6812, "longitude": 139.7671, "horizontalAccuracy": 10.5, "timeStamp": 1700000000000}
					}
				]
			}`))
		case "/fmipservice/client/web/playSound":
			playSoundCalls.Add(1)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"statusCode":"200"}`))
		case "/fmipservice/client/web/lostDevice":
			lostCalls.Add(1)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"statusCode":"200"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	stateDir := t.TempDir()
	seedSessionWithWS(t, stateDir, "alice@example.com", now, srv.URL)
	eps := &auth.Endpoints{IDMSA: srv.URL, Auth: srv.URL + "/appleauth/auth", Home: srv.URL, Setup: srv.URL + "/setup/ws/1"}
	opts := app.Options{Now: func() time.Time { return now }, Endpoints: eps}

	// devices list
	code, stdout, stderr := runCLI([]string{"devices", "list", "--account", "alice@example.com", "--state-dir", stateDir, "--config-dir", stateDir}, opts)
	if code != apperr.ExitOK {
		t.Fatalf("devices list exit=%d stderr=%s", code, stderr)
	}
	var devs []map[string]any
	if err := json.Unmarshal([]byte(stdout), &devs); err != nil || len(devs) != 1 || devs[0]["id"] != "dev-1" {
		t.Fatalf("unexpected devices list stdout=%s err=%v", stdout, err)
	}

	// devices locate by name
	code, stdout, stderr = runCLI([]string{"devices", "locate", "my iphone", "--account", "alice@example.com", "--state-dir", stateDir, "--config-dir", stateDir}, opts)
	if code != apperr.ExitOK {
		t.Fatalf("devices locate exit=%d stderr=%s", code, stderr)
	}
	var loc map[string]any
	if err := json.Unmarshal([]byte(stdout), &loc); err != nil || loc["latitude"] != 35.6812 {
		t.Fatalf("unexpected locate stdout=%s err=%v", stdout, err)
	}

	// devices play-sound
	code, _, stderr = runCLI([]string{"devices", "play-sound", "dev-1", "--account", "alice@example.com", "--state-dir", stateDir, "--config-dir", stateDir}, opts)
	if code != apperr.ExitOK || playSoundCalls.Load() != 1 {
		t.Fatalf("play-sound exit=%d calls=%d stderr=%s", code, playSoundCalls.Load(), stderr)
	}

	// devices lost-mode without --yes -> usage error (exit 2)
	code, _, _ = runCLI([]string{"devices", "lost-mode", "dev-1", "--phone", "090-0000-0000", "--account", "alice@example.com", "--state-dir", stateDir, "--config-dir", stateDir}, opts)
	if code != apperr.ExitUsage || lostCalls.Load() != 0 {
		t.Fatalf("expected ExitUsage without --yes, got exit=%d calls=%d", code, lostCalls.Load())
	}

	// devices lost-mode with --yes -> ok
	code, _, stderr = runCLI([]string{"devices", "lost-mode", "dev-1", "--phone", "090-0000-0000", "--yes", "--account", "alice@example.com", "--state-dir", stateDir, "--config-dir", stateDir}, opts)
	if code != apperr.ExitOK || lostCalls.Load() != 1 {
		t.Fatalf("lost-mode exit=%d calls=%d stderr=%s", code, lostCalls.Load(), stderr)
	}

	// Find My 450 without password file -> ExitAuth (4)
	force450.Store(true)
	code, _, _ = runCLI([]string{"devices", "list", "--account", "alice@example.com", "--state-dir", stateDir, "--config-dir", stateDir}, opts)
	if code != apperr.ExitAuth {
		t.Fatalf("expected ExitAuth on 450, got %d", code)
	}
}

func TestAccountCommandsAndSingle401Recovery(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	var storageAttempts atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/setup/web/device/getDevices":
			_, _ = w.Write([]byte(`{"devices":[{"name":"MacBook","modelDisplayName":"MacBook Pro","osVersion":"15.2"}]}`))
		case "/setup/web/family/getFamilyDetails":
			_, _ = w.Write([]byte(`{"familyMembers":[{"fullName":"Alice Example","appleId":"alice@example.com","isOrganizer":true}]}`))
		case "/setup/ws/1/storageUsageInfo":
			if storageAttempts.Add(1) == 1 {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(`{"storageUsageInfo":{"totalStorageInBytes":200000000000,"usedStorageInBytes":50000000000},"quotaStatus":{"paidQuota":true}}`))
		case "/setup/ws/1/validate":
			_, _ = w.Write([]byte(`{"hsaTrustedBrowser":true,"hsaChallengeRequired":false,"dsInfo":{"appleId":"alice@example.com"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	stateDir := t.TempDir()
	seedSessionWithWS(t, stateDir, "alice@example.com", now, srv.URL)
	eps := &auth.Endpoints{IDMSA: srv.URL, Auth: srv.URL + "/appleauth/auth", Home: srv.URL, Setup: srv.URL + "/setup/ws/1"}
	opts := app.Options{Now: func() time.Time { return now }, Endpoints: eps}

	// account devices
	code, stdout, stderr := runCLI([]string{"account", "devices", "--account", "alice@example.com", "--state-dir", stateDir, "--config-dir", stateDir}, opts)
	if code != apperr.ExitOK {
		t.Fatalf("account devices exit=%d stderr=%s", code, stderr)
	}
	var devs []map[string]any
	if err := json.Unmarshal([]byte(stdout), &devs); err != nil || len(devs) != 1 || devs[0]["name"] != "MacBook" {
		t.Fatalf("unexpected account devices stdout=%s", stdout)
	}

	// account family
	code, stdout, stderr = runCLI([]string{"account", "family", "--account", "alice@example.com", "--state-dir", stateDir, "--config-dir", stateDir}, opts)
	if code != apperr.ExitOK {
		t.Fatalf("account family exit=%d stderr=%s", code, stderr)
	}
	var fam []map[string]any
	if err := json.Unmarshal([]byte(stdout), &fam); err != nil || len(fam) != 1 || fam[0]["fullName"] != "Alice Example" {
		t.Fatalf("unexpected account family stdout=%s", stdout)
	}

	// account storage: first 401 triggers /validate and succeeds on retry
	code, stdout, stderr = runCLI([]string{"account", "storage", "--account", "alice@example.com", "--state-dir", stateDir, "--config-dir", stateDir}, opts)
	if code != apperr.ExitOK {
		t.Fatalf("account storage exit=%d stderr=%s", code, stderr)
	}
	var st map[string]any
	if err := json.Unmarshal([]byte(stdout), &st); err != nil || st["used_percent"] != 25.0 {
		t.Fatalf("unexpected account storage stdout=%s", stdout)
	}
}
