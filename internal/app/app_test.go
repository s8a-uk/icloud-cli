package app_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/s8a-uk/icloud-cli/internal/app"
	"github.com/s8a-uk/icloud-cli/internal/apperr"
	"github.com/s8a-uk/icloud-cli/internal/icloud/auth"
	"github.com/s8a-uk/icloud-cli/internal/icloud/cookiejar"
	"github.com/s8a-uk/icloud-cli/internal/session"
)

func seedSession(t *testing.T, stateDir, account string, now, desExp, hsaExp time.Time, tok, trustTok, scnt, desVal string) {
	t.Helper()
	store := session.NewStore(stateDir, account)
	jar := cookiejar.New()
	jar.SetNow(func() time.Time { return now })
	jar.Load([]cookiejar.Entry{
		{Name: "DES123456", Value: desVal, Domain: "idmsa.apple.com", Path: "/", Expires: desExp, Secure: false},
		{Name: "X-APPLE-WEBAUTH-HSA-TRUST", Value: "hsa-val", Domain: "icloud.com", Path: "/", Expires: hsaExp, Secure: false},
		{Name: "X-APPLE-WEBAUTH-TOKEN", Value: "web-val", Domain: "icloud.com", Path: "/", Expires: now.Add(30 * 24 * time.Hour), Secure: false},
	})
	data := &session.Data{
		AccountName:     account,
		SessionID:       "sid-1",
		SCNT:            scnt,
		SessionToken:    tok,
		TrustToken:      trustTok,
		AccountCountry:  "JPN",
		LastValidatedAt: now.Add(-1 * time.Hour),
		LastTrustedAt:   now.Add(-20 * 24 * time.Hour),
	}
	if err := store.Save(data, jar); err != nil {
		t.Fatalf("seedSession save: %v", err)
	}
}

func runCLI(args []string, opts app.Options) (int, string, string) {
	var stdout, stderr bytes.Buffer
	opts.Stdout = &stdout
	opts.Stderr = &stderr
	if opts.Stdin == nil {
		opts.Stdin = strings.NewReader("")
	}
	code := app.Run(context.Background(), args, opts)
	return code, stdout.String(), stderr.String()
}

func TestAuthRenewSkippedAndRenewed(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	var trustCalls atomic.Int32
	var twoFACalls atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/setup/ws/1/validate":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"hsaTrustedBrowser":true,"hsaChallengeRequired":false,"dsInfo":{"appleId":"alice@example.com"},"webservices":{"findme":{"url":"https://p01-fmipweb.icloud.com:443","status":"active"}}}`))
		case "/appleauth/auth/2sv/trust":
			trustCalls.Add(1)
			w.Header().Set("X-Apple-TwoSV-Trust-Token", "new-trust-token-999")
			http.SetCookie(w, &http.Cookie{
				Name:    "DES123456",
				Value:   "new-des-value",
				Domain:  "idmsa.apple.com",
				Path:    "/",
				Expires: now.Add(30 * 24 * time.Hour),
			})
			w.WriteHeader(http.StatusNoContent)
		case "/setup/ws/1/accountLogin":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"webservices":{"findme":{"url":"https://p01-fmipweb.icloud.com:443","status":"active"}}}`))
		case "/appleauth/auth/verify/trusteddevice/securitycode":
			twoFACalls.Add(1)
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	eps := &auth.Endpoints{
		IDMSA: srv.URL,
		Auth:  srv.URL + "/appleauth/auth",
		Home:  srv.URL,
		Setup: srv.URL + "/setup/ws/1",
	}

	// Case 1: DES expires in 20 days (>= 14d) -> skipped.
	stateDir1 := t.TempDir()
	seedSession(t, stateDir1, "alice@example.com", now, now.Add(20*24*time.Hour), now.Add(90*24*time.Hour), "tok", "old-trust", "scnt1", "old-des")

	code, stdout, stderr := runCLI(
		[]string{"auth", "renew", "--account", "alice@example.com", "--state-dir", stateDir1, "--config-dir", stateDir1},
		app.Options{Now: func() time.Time { return now }, Endpoints: eps},
	)
	if code != apperr.ExitOK {
		t.Fatalf("expected exit 0, got %d (stderr=%s)", code, stderr)
	}
	if trustCalls.Load() != 0 {
		t.Fatalf("expected 0 /2sv/trust calls when >14d remaining, got %d", trustCalls.Load())
	}
	var skipped map[string]any
	if err := json.Unmarshal([]byte(stdout), &skipped); err != nil {
		t.Fatalf("unmarshal stdout: %v", err)
	}
	if skipped["action"] != "skipped" {
		t.Fatalf("expected action=skipped, got %v", skipped["action"])
	}

	// Case 2: DES expires in 10 days (< 14d), HSA-TRUST in 90 days -> renewed!
	stateDir2 := t.TempDir()
	seedSession(t, stateDir2, "alice@example.com", now, now.Add(10*24*time.Hour), now.Add(90*24*time.Hour), "tok", "old-trust", "scnt1", "old-des")

	code, stdout, stderr = runCLI(
		[]string{"auth", "renew", "--account", "alice@example.com", "--state-dir", stateDir2, "--config-dir", stateDir2},
		app.Options{Now: func() time.Time { return now }, Endpoints: eps},
	)
	if code != apperr.ExitOK {
		t.Fatalf("expected exit 0, got %d (stderr=%s)", code, stderr)
	}
	if trustCalls.Load() != 1 {
		t.Fatalf("expected 1 /2sv/trust call, got %d", trustCalls.Load())
	}
	if twoFACalls.Load() != 0 {
		t.Fatalf("expected 0 automatic 2FA calls, got %d", twoFACalls.Load())
	}
	var renewed map[string]any
	if err := json.Unmarshal([]byte(stdout), &renewed); err != nil {
		t.Fatalf("unmarshal stdout: %v", err)
	}
	if renewed["action"] != "renewed" || renewed["trust_token_changed"] != true {
		t.Fatalf("unexpected renew result: %+v", renewed)
	}
}

func TestAuthRenewPreservesSessionOn503AndDetectsEarlyRevocation(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	var statusToReturn atomic.Int32
	statusToReturn.Store(http.StatusServiceUnavailable)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(int(statusToReturn.Load()))
	}))
	defer srv.Close()

	eps := &auth.Endpoints{
		IDMSA: srv.URL,
		Auth:  srv.URL + "/appleauth/auth",
		Home:  srv.URL,
		Setup: srv.URL + "/setup/ws/1",
	}

	stateDir := t.TempDir()
	seedSession(t, stateDir, "alice@example.com", now, now.Add(20*24*time.Hour), now.Add(90*24*time.Hour), "tok", "trust", "scnt", "des")

	// 503 -> ExitServer (8) and session remains intact.
	code, _, stderr := runCLI(
		[]string{"auth", "renew", "--account", "alice@example.com", "--state-dir", stateDir, "--config-dir", stateDir},
		app.Options{Now: func() time.Time { return now }, Endpoints: eps},
	)
	if code != apperr.ExitServer {
		t.Fatalf("expected exit 8 on 503, got %d (stderr=%s)", code, stderr)
	}
	store := session.NewStore(stateDir, "alice@example.com")
	if _, _, existed, err := store.Load(); err != nil || !existed {
		t.Fatalf("session must be preserved on 503 (existed=%v err=%v)", existed, err)
	}

	// 421 before deadline -> ExitAuth (4) with session_revoked_before_expiry.
	statusToReturn.Store(421)
	code, _, stderr = runCLI(
		[]string{"auth", "renew", "--account", "alice@example.com", "--state-dir", stateDir, "--config-dir", stateDir},
		app.Options{Now: func() time.Time { return now }, Endpoints: eps},
	)
	if code != apperr.ExitAuth {
		t.Fatalf("expected exit 4 on 421, got %d", code)
	}
	if !strings.Contains(stderr, "session_revoked_before_expiry") {
		t.Fatalf("expected session_revoked_before_expiry in stderr, got: %s", stderr)
	}
}

func TestNoSecretLeak(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	canaries := []string{
		"CANARY_PASSWORD_9911",
		"CANARY_SESSION_TOK_9922",
		"CANARY_TRUST_TOK_9933",
		"CANARY_SCNT_9944",
		"CANARY_DES_COOKIE_9955",
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/setup/ws/1/validate":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"hsaTrustedBrowser":true,"hsaChallengeRequired":false,"dsInfo":{"appleId":"alice@example.com"}}`))
		case "/appleauth/auth/2sv/trust":
			w.Header().Set("X-Apple-TwoSV-Trust-Token", canaries[2])
			w.WriteHeader(http.StatusNoContent)
		case "/setup/ws/1/accountLogin":
			_, _ = w.Write([]byte(`{"webservices":{}}`))
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer srv.Close()

	eps := &auth.Endpoints{
		IDMSA: srv.URL,
		Auth:  srv.URL + "/appleauth/auth",
		Home:  srv.URL,
		Setup: srv.URL + "/setup/ws/1",
	}

	stateDir := t.TempDir()
	pwPath := filepath.Join(stateDir, "pw")
	if err := os.WriteFile(pwPath, []byte(canaries[0]+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	seedSession(t, stateDir, "alice@example.com", now, now.Add(5*24*time.Hour), now.Add(90*24*time.Hour), canaries[1], canaries[2], canaries[3], canaries[4])

	invocations := [][]string{
		{"auth", "status", "--account", "alice@example.com", "--state-dir", stateDir, "--config-dir", stateDir},
		{"auth", "status", "--check", "--account", "alice@example.com", "--state-dir", stateDir, "--config-dir", stateDir},
		{"auth", "renew", "--account", "alice@example.com", "--state-dir", stateDir, "--config-dir", stateDir},
		{"doctor", "--account", "alice@example.com", "--state-dir", stateDir, "--config-dir", stateDir},
		{"version"},
		{"schema"},
		{"completion", "bash"},
	}

	for _, args := range invocations {
		_, stdout, stderr := runCLI(args, app.Options{Now: func() time.Time { return now }, Endpoints: eps})
		combined := stdout + "\n" + stderr
		for _, canary := range canaries {
			if strings.Contains(combined, canary) {
				t.Fatalf("secret canary %q leaked in command %v\nstdout=%s\nstderr=%s", canary, args, stdout, stderr)
			}
		}
	}
}
