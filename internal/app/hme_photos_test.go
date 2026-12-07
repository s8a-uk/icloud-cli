package app_test

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/s8a-uk/icloud-cli/internal/app"
	"github.com/s8a-uk/icloud-cli/internal/apperr"
	"github.com/s8a-uk/icloud-cli/internal/icloud/auth"
	"github.com/s8a-uk/icloud-cli/internal/icloud/cookiejar"
	"github.com/s8a-uk/icloud-cli/internal/session"
)

func seedHMEPhotosSession(t *testing.T, stateDir, account string, now time.Time, baseURL string) {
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
			"premiummailsettings": {URL: baseURL, Status: "active"},
			"ckdatabasews":        {URL: baseURL, Status: "active"},
		},
	}
	if err := store.Save(data, jar); err != nil {
		t.Fatalf("seedHMEPhotosSession: %v", err)
	}
}

func TestHideMyEmailAndPhotosCommands(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	albumNameB64 := base64.StdEncoding.EncodeToString([]byte("Favorites"))
	fileNameB64 := base64.StdEncoding.EncodeToString([]byte("IMG_0001.HEIC"))

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/hme/list":
			_, _ = w.Write([]byte(`{"result":{"hmeEmails":[{"anonymousId":"anon-1","hme":"abc@icloud.com","label":"Shopping","isActive":true}]}}`))
		case "/v1/hme/generate":
			_, _ = w.Write([]byte(`{"result":{"hme":"new.alias@icloud.com"}}`))
		case "/v1/hme/reserve":
			_, _ = w.Write([]byte(`{"result":{"hme":{"anonymousId":"anon-2","hme":"new.alias@icloud.com","label":"News","isActive":true}}}`))
		case "/v1/hme/deactivate", "/v1/hme/reactivate", "/v1/hme/delete":
			_, _ = w.Write([]byte(`{"result":{}}`))
		case "/database/1/com.apple.photos.cloud/production/private/internal/records/query/batch":
			_, _ = w.Write([]byte(`{"batch":[{"records":[{"recordName":"count-1","recordType":"HyperionIndexCountLookup","fields":{"itemCount":{"value":4321}}}]}]}`))
		case "/database/1/com.apple.photos.cloud/production/private/records/query":
			var req map[string]any
			_ = json.NewDecoder(r.Body).Decode(&req)
			q, _ := req["query"].(map[string]any)
			rt, _ := q["recordType"].(string)
			if rt == "CPLAlbumByPositionLive" {
				_, _ = w.Write([]byte(`{"records":[{"recordName":"alb-1","recordType":"CPLAlbum","fields":{"albumNameEnc":{"value":"` + albumNameB64 + `"},"albumType":{"value":6}}}]}`))
			} else {
				_, _ = w.Write([]byte(`{"records":[{"recordName":"img-1","recordType":"CPLMaster","fields":{"filenameEnc":{"value":"` + fileNameB64 + `"},"itemType":{"value":"public.heic"},"resOriginalWidth":{"value":4032},"resOriginalHeight":{"value":3024}}}]}`))
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	stateDir := t.TempDir()
	seedHMEPhotosSession(t, stateDir, "alice@example.com", now, srv.URL)
	eps := &auth.Endpoints{IDMSA: srv.URL, Auth: srv.URL + "/appleauth/auth", Home: srv.URL, Setup: srv.URL + "/setup/ws/1"}
	opts := app.Options{Now: func() time.Time { return now }, Endpoints: eps}

	// hidemyemail list
	code, stdout, stderr := runCLI([]string{"hidemyemail", "list", "--account", "alice@example.com", "--state-dir", stateDir, "--config-dir", stateDir}, opts)
	if code != apperr.ExitOK {
		t.Fatalf("hme list exit=%d stderr=%s", code, stderr)
	}
	var list []map[string]any
	if err := json.Unmarshal([]byte(stdout), &list); err != nil || len(list) != 1 || list[0]["anonymousId"] != "anon-1" {
		t.Fatalf("unexpected hme list stdout=%s", stdout)
	}

	// hidemyemail generate --reserve
	code, stdout, stderr = runCLI([]string{"hidemyemail", "generate", "--reserve", "--label", "News", "--account", "alice@example.com", "--state-dir", stateDir, "--config-dir", stateDir}, opts)
	if code != apperr.ExitOK {
		t.Fatalf("hme generate exit=%d stderr=%s", code, stderr)
	}
	var gen map[string]any
	if err := json.Unmarshal([]byte(stdout), &gen); err != nil || gen["reserved"] != true || gen["anonymousId"] != "anon-2" {
		t.Fatalf("unexpected hme generate stdout=%s", stdout)
	}

	// hidemyemail delete requires --yes
	code, _, _ = runCLI([]string{"hidemyemail", "delete", "anon-1", "--account", "alice@example.com", "--state-dir", stateDir, "--config-dir", stateDir}, opts)
	if code != apperr.ExitUsage {
		t.Fatalf("expected ExitUsage without --yes, got %d", code)
	}
	code, _, stderr = runCLI([]string{"hidemyemail", "delete", "anon-1", "--yes", "--account", "alice@example.com", "--state-dir", stateDir, "--config-dir", stateDir}, opts)
	if code != apperr.ExitOK {
		t.Fatalf("hme delete exit=%d stderr=%s", code, stderr)
	}

	// photos count, albums & list with --offset
	code, stdout, stderr = runCLI([]string{"photos", "count", "--account", "alice@example.com", "--state-dir", stateDir, "--config-dir", stateDir}, opts)
	if code != apperr.ExitOK {
		t.Fatalf("photos count exit=%d stderr=%s", code, stderr)
	}
	var cnt map[string]any
	if err := json.Unmarshal([]byte(stdout), &cnt); err != nil || cnt["count"] != float64(4321) {
		t.Fatalf("unexpected photos count stdout=%s", stdout)
	}

	code, stdout, stderr = runCLI([]string{"photos", "albums", "--account", "alice@example.com", "--state-dir", stateDir, "--config-dir", stateDir}, opts)
	if code != apperr.ExitOK {
		t.Fatalf("photos albums exit=%d stderr=%s", code, stderr)
	}
	var albums []map[string]any
	if err := json.Unmarshal([]byte(stdout), &albums); err != nil || len(albums) != 1 || albums[0]["name"] != "Favorites" {
		t.Fatalf("unexpected photos albums stdout=%s", stdout)
	}

	code, stdout, stderr = runCLI([]string{"photos", "list", "--limit", "10", "--offset", "20", "--account", "alice@example.com", "--state-dir", stateDir, "--config-dir", stateDir}, opts)
	if code != apperr.ExitOK {
		t.Fatalf("photos list exit=%d stderr=%s", code, stderr)
	}
	var assets []map[string]any
	if err := json.Unmarshal([]byte(stdout), &assets); err != nil || len(assets) != 1 || assets[0]["filename"] != "IMG_0001.HEIC" {
		t.Fatalf("unexpected photos list stdout=%s", stdout)
	}
}
