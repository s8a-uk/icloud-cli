package app_test

import (
	"crypto/rand"
	"encoding/base64"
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
	"github.com/s8a-uk/icloud-cli/internal/session"
)

func TestAuthLogin2FAAndLogoutKeepTrust(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	var auto2FARequests atomic.Int32
	var verifyCalls atomic.Int32
	var trustCalls atomic.Int32

	// Non-zero 256-byte serverB for mock SRP challenge
	serverB := make([]byte, 256)
	_, _ = rand.Read(serverB)
	serverB[0] |= 1
	salt := []byte("0123456789abcdef")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/appleauth/auth/authorize/signin":
			w.WriteHeader(http.StatusOK)
		case "/appleauth/auth/signin/init":
			w.Header().Set("Content-Type", "application/json")
			resp := map[string]any{
				"salt":      base64.StdEncoding.EncodeToString(salt),
				"b":         base64.StdEncoding.EncodeToString(serverB),
				"iteration": 1000,
				"protocol":  "s2k",
				"c":         "c-token-1",
			}
			_ = json.NewEncoder(w).Encode(resp)
		case "/appleauth/auth/signin/complete":
			w.Header().Set("X-Apple-ID-Session-Id", "sid-2fa")
			w.Header().Set("scnt", "scnt-2fa")
			w.Header().Set("X-Apple-Session-Token", "st-initial")
			w.WriteHeader(http.StatusConflict) // 409: 2FA required
		case "/appleauth/auth/verify/trusteddevice/securitycode":
			if r.Method == http.MethodPut {
				auto2FARequests.Add(1)
				w.WriteHeader(http.StatusAccepted)
				return
			}
			verifyCalls.Add(1)
			w.WriteHeader(http.StatusNoContent)
		case "/appleauth/auth/2sv/trust":
			trustCalls.Add(1)
			w.Header().Set("X-Apple-Session-Token", "st-trusted")
			w.Header().Set("X-Apple-TwoSV-Trust-Token", "tt-trusted")
			http.SetCookie(w, &http.Cookie{
				Name:    "DES999",
				Value:   "des-trusted",
				Domain:  "idmsa.apple.com",
				Path:    "/",
				Expires: now.Add(30 * 24 * time.Hour),
			})
			w.WriteHeader(http.StatusNoContent)
		case "/setup/ws/1/accountLogin":
			http.SetCookie(w, &http.Cookie{
				Name:    "X-APPLE-WEBAUTH-HSA-TRUST",
				Value:   "hsa-trusted",
				Domain:  "icloud.com",
				Path:    "/",
				Expires: now.Add(90 * 24 * time.Hour),
			})
			http.SetCookie(w, &http.Cookie{
				Name:    "X-APPLE-WEBAUTH-TOKEN",
				Value:   "web-trusted",
				Domain:  "icloud.com",
				Path:    "/",
				Expires: now.Add(30 * 24 * time.Hour),
			})
			_, _ = w.Write([]byte(`{"dsInfo":{"dsid":"123456789"},"webservices":{"findme":{"url":"https://p01-fmipweb.icloud.com:443"}}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	stateDir := t.TempDir()
	pwFile := filepath.Join(stateDir, "pw")
	if err := os.WriteFile(pwFile, []byte("my-pass\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	eps := &auth.Endpoints{IDMSA: srv.URL, Auth: srv.URL + "/appleauth/auth", Home: srv.URL, Setup: srv.URL + "/setup/ws/1"}
	opts := app.Options{Now: func() time.Time { return now }, Endpoints: eps}

	// Step 1: auth login hits 409 -> exit 4, must NOT auto-send 2FA code.
	code, _, stderr := runCLI([]string{"auth", "login", "--account", "alice@example.com", "--password-file", pwFile, "--state-dir", stateDir, "--config-dir", stateDir}, opts)
	if code != apperr.ExitAuth {
		t.Fatalf("expected ExitAuth (4), got %d (stderr=%s)", code, stderr)
	}
	if auto2FARequests.Load() != 0 {
		t.Fatalf("must not auto-send 2FA code on login without --send-2fa, got %d calls", auto2FARequests.Load())
	}

	// Step 2: auth 2fa --code 123456 -> verifies, trusts, logs in, saves DSID and cookies.
	code, stdout, stderr := runCLI([]string{"auth", "2fa", "--code", "123456", "--account", "alice@example.com", "--state-dir", stateDir, "--config-dir", stateDir}, opts)
	if code != apperr.ExitOK {
		t.Fatalf("auth 2fa exit=%d stderr=%s", code, stderr)
	}
	if verifyCalls.Load() != 1 || trustCalls.Load() != 1 {
		t.Fatalf("expected 1 verify and 1 trust call, got %d / %d", verifyCalls.Load(), trustCalls.Load())
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(stdout), &out); err != nil || out["authenticated"] != true || out["trust_token_sha256_prefix"] == "" {
		t.Fatalf("unexpected auth 2fa output: %s", stdout)
	}

	// Verify DSID persisted
	store := session.NewStore(stateDir, "alice@example.com")
	data, _, _, err := store.Load()
	if err != nil || data.DSID != "123456789" {
		t.Fatalf("expected DSID=123456789, got %q (err=%v)", data.DSID, err)
	}

	// Seed real Apple-domain cookies (httptest runs on 127.0.0.1 so RFC 6265 ignores foreign Set-Cookie domains)
	seedSession(t, stateDir, "alice@example.com", now, now.Add(30*24*time.Hour), now.Add(90*24*time.Hour), "st-trusted", "tt-trusted", "scnt-2fa", "des-trusted")

	// Step 3: auth logout --keep-trust keeps DES/HSA-TRUST while clearing session_token.
	code, _, stderr = runCLI([]string{"auth", "logout", "--keep-trust", "--account", "alice@example.com", "--state-dir", stateDir, "--config-dir", stateDir}, opts)
	if code != apperr.ExitOK {
		t.Fatalf("auth logout exit=%d stderr=%s", code, stderr)
	}
	data, jar, existed, err := store.Load()
	if err != nil || !existed || data.SessionToken != "" || data.TrustToken != "tt-trusted" {
		t.Fatalf("unexpected state after logout --keep-trust: existed=%v data=%+v err=%v", existed, data, err)
	}
	jar.SetNow(func() time.Time { return now })
	if _, _, ok := jar.TrustDeadline(); !ok {
		t.Fatal("expected trust cookies to remain after logout --keep-trust")
	}
}

// Find My answers 450 until a step unlocks it: saved session_token, then one-factor login, then SRP.
func TestFindMyReauthOn450(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	const cause = "one-factor login failed first (invalid_credentials, HTTP 421)"
	for _, tc := range []struct {
		name                 string
		tokenUnlocks         bool
		password             bool
		oneFactorStatus      int
		srpStatus            int
		wantCode             int
		wantToken, wantOne   int32
		wantSRP              int32
		wantStderr, noStderr string
	}{
		{name: "token without a password", tokenUnlocks: true, wantToken: 1, noStderr: "note:"},
		{name: "token before the password", tokenUnlocks: true, password: true, wantToken: 1, noStderr: "note:"},
		{name: "token fails, no password", wantCode: apperr.ExitAuth, wantToken: 1, wantStderr: "findmy_reauth_required"},
		{name: "one-factor", password: true, oneFactorStatus: 200, wantToken: 1, wantOne: 1, noStderr: "note:"},
		// SRP ends with a second token login.
		{name: "SRP", password: true, oneFactorStatus: 421, srpStatus: 200, wantToken: 2, wantOne: 1, wantSRP: 1, wantStderr: cause},
		{name: "SRP rejected", password: true, oneFactorStatus: 421, srpStatus: 403, wantCode: apperr.ExitAuth, wantToken: 1, wantOne: 1, wantSRP: 1, wantStderr: cause},
		{name: "SRP needs 2FA", password: true, oneFactorStatus: 421, srpStatus: 409, wantCode: apperr.ExitAuth, wantToken: 1, wantOne: 1, wantSRP: 1, wantStderr: cause},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var unlocked, srpDone atomic.Bool
			var token, one, srp atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/fmipservice/client/web/initClient":
					if !unlocked.Load() {
						w.WriteHeader(450)
						return
					}
					_, _ = w.Write([]byte(`{"content":[{"id":"dev-1","name":"iPhone"}]}`))
				case "/setup/ws/1/accountLogin":
					var body map[string]any
					_ = json.NewDecoder(r.Body).Decode(&body)
					if body["appName"] == "find" {
						one.Add(1)
						if tc.oneFactorStatus != 200 {
							w.WriteHeader(tc.oneFactorStatus)
							return
						}
						unlocked.Store(true)
					} else {
						token.Add(1)
						if tc.tokenUnlocks || srpDone.Load() {
							unlocked.Store(true)
						}
					}
					_, _ = w.Write([]byte(`{"dsInfo":{"dsid":"999"}}`))
				case "/appleauth/auth/authorize/signin":
				case "/appleauth/auth/signin/init":
					b := make([]byte, 256)
					b[0], b[255] = 1, 7
					_ = json.NewEncoder(w).Encode(map[string]any{
						"salt": base64.StdEncoding.EncodeToString([]byte("0123456789abcdef")), "b": base64.StdEncoding.EncodeToString(b),
						"iteration": 1000, "protocol": "s2k", "c": "c1",
					})
				case "/appleauth/auth/signin/complete":
					srp.Add(1)
					srpDone.Store(tc.srpStatus == 200)
					w.WriteHeader(tc.srpStatus)
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()

			stateDir := t.TempDir()
			seedSessionWithWS(t, stateDir, "alice@example.com", now, srv.URL)
			args := []string{"devices", "list", "--account", "alice@example.com", "--state-dir", stateDir, "--config-dir", stateDir}
			if tc.password {
				pwFile := filepath.Join(stateDir, "pw")
				if err := os.WriteFile(pwFile, []byte("canary-pw\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				args = append(args, "--password-file", pwFile)
			}
			eps := &auth.Endpoints{IDMSA: srv.URL, Auth: srv.URL + "/appleauth/auth", Home: srv.URL, Setup: srv.URL + "/setup/ws/1"}
			code, stdout, stderr := runCLI(args, app.Options{Now: func() time.Time { return now }, Endpoints: eps})

			if code != tc.wantCode {
				t.Fatalf("exit=%d, want %d (stderr=%s)", code, tc.wantCode, stderr)
			}
			if token.Load() != tc.wantToken || one.Load() != tc.wantOne || srp.Load() != tc.wantSRP {
				t.Errorf("token/one-factor/SRP calls = %d/%d/%d, want %d/%d/%d", token.Load(), one.Load(), srp.Load(), tc.wantToken, tc.wantOne, tc.wantSRP)
			}
			if !strings.Contains(stderr, tc.wantStderr) || (tc.noStderr != "" && strings.Contains(stderr, tc.noStderr)) || strings.Contains(stderr, "canary-pw") {
				t.Errorf("unexpected stderr: %s", stderr)
			}
			var devs []map[string]any
			if code == apperr.ExitOK {
				if err := json.Unmarshal([]byte(stdout), &devs); err != nil || len(devs) != 1 || devs[0]["id"] != "dev-1" {
					t.Errorf("unexpected stdout: %s", stdout)
				}
			} else if stdout != "" {
				t.Errorf("stdout must stay empty on errors: %s", stdout)
			}
		})
	}
}
