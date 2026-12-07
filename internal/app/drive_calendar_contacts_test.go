package app_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/s8a-uk/icloud-cli/internal/app"
	"github.com/s8a-uk/icloud-cli/internal/apperr"
	"github.com/s8a-uk/icloud-cli/internal/icloud/auth"
	"github.com/s8a-uk/icloud-cli/internal/icloud/cookiejar"
	"github.com/s8a-uk/icloud-cli/internal/session"
)

func seedDriveCalendarContactsSession(t *testing.T, stateDir, account string, now time.Time, baseURL string) {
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
			"drivews":  {URL: baseURL, Status: "active"},
			"docws":    {URL: baseURL, Status: "active"},
			"calendar": {URL: baseURL, Status: "active"},
			"contacts": {URL: baseURL, Status: "active"},
		},
	}
	if err := store.Save(data, jar); err != nil {
		t.Fatalf("seedDriveCalendarContactsSession: %v", err)
	}
}

func TestDriveCommands(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/retrieveItemDetailsInFolders":
			var req []map[string]any
			_ = json.NewDecoder(r.Body).Decode(&req)
			id, _ := req[0]["drivewsid"].(string)
			if id == "FOLDER::com.apple.CloudDocs::root" {
				_, _ = w.Write([]byte(`[{
					"drivewsid":"FOLDER::com.apple.CloudDocs::root",
					"name":"root",
					"type":"FOLDER",
					"items":[
						{"drivewsid":"FOLDER::com.apple.CloudDocs::docs","name":"Docs","type":"FOLDER","etag":"e1"},
						{"drivewsid":"FILE::com.apple.CloudDocs::note1","docwsid":"note1","zone":"com.apple.CloudDocs","name":"hello","extension":"txt","type":"FILE","etag":"e2","size":11}
					]
				}]`))
			} else {
				_, _ = w.Write([]byte(`[{"drivewsid":"FOLDER::com.apple.CloudDocs::docs","name":"Docs","type":"FOLDER","items":[]}]`))
			}
		case "/ws/com.apple.CloudDocs/download/by_id":
			_, _ = w.Write([]byte(`{"data_token":{"url":"` + srvURL + `/blob/hello.txt"}}`))
		case "/blob/hello.txt":
			_, _ = w.Write([]byte("hello world"))
		case "/createFolders":
			_, _ = w.Write([]byte(`{"folders":[{"name":"NewDir"}]}`))
		case "/renameItems":
			_, _ = w.Write([]byte(`{"items":[{"name":"renamed.txt"}]}`))
		case "/moveItemsToTrash":
			_, _ = w.Write([]byte(`{"items":[{"status":"OK"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	stateDir := t.TempDir()
	seedDriveCalendarContactsSession(t, stateDir, "alice@example.com", now, srv.URL)
	eps := &auth.Endpoints{IDMSA: srv.URL, Auth: srv.URL + "/appleauth/auth", Home: srv.URL, Setup: srv.URL + "/setup/ws/1"}
	opts := app.Options{Now: func() time.Time { return now }, Endpoints: eps}

	// drive ls
	code, stdout, stderr := runCLI([]string{"drive", "ls", "--account", "alice@example.com", "--state-dir", stateDir, "--config-dir", stateDir}, opts)
	if code != apperr.ExitOK {
		t.Fatalf("drive ls exit=%d stderr=%s", code, stderr)
	}
	var items []map[string]any
	if err := json.Unmarshal([]byte(stdout), &items); err != nil || len(items) != 2 {
		t.Fatalf("unexpected drive ls stdout=%s err=%v", stdout, err)
	}

	// drive get
	outFile := filepath.Join(t.TempDir(), "hello.txt")
	code, _, stderr = runCLI([]string{"drive", "get", "hello.txt", "--out", outFile, "--account", "alice@example.com", "--state-dir", stateDir, "--config-dir", stateDir}, opts)
	if code != apperr.ExitOK {
		t.Fatalf("drive get exit=%d stderr=%s", code, stderr)
	}
	got, err := os.ReadFile(outFile)
	if err != nil || string(got) != "hello world" {
		t.Fatalf("unexpected downloaded file content=%q err=%v", string(got), err)
	}
	code, _, _ = runCLI([]string{"drive", "get", "hello.txt", "--out", outFile, "--account", "alice@example.com", "--state-dir", stateDir, "--config-dir", stateDir}, opts)
	if code != apperr.ExitUsage {
		t.Fatalf("expected ExitUsage when output exists without --force, got %d", code)
	}
	code, _, stderr = runCLI([]string{"drive", "get", "hello.txt", "--out", outFile, "--force", "--account", "alice@example.com", "--state-dir", stateDir, "--config-dir", stateDir}, opts)
	if code != apperr.ExitOK {
		t.Fatalf("drive get --force exit=%d stderr=%s", code, stderr)
	}

	// drive mkdir & rename
	code, _, stderr = runCLI([]string{"drive", "mkdir", "/", "NewDir", "--account", "alice@example.com", "--state-dir", stateDir, "--config-dir", stateDir}, opts)
	if code != apperr.ExitOK {
		t.Fatalf("drive mkdir exit=%d stderr=%s", code, stderr)
	}
	code, _, stderr = runCLI([]string{"drive", "rename", "hello.txt", "renamed.txt", "--account", "alice@example.com", "--state-dir", stateDir, "--config-dir", stateDir}, opts)
	if code != apperr.ExitOK {
		t.Fatalf("drive rename exit=%d stderr=%s", code, stderr)
	}

	// drive trash requires --yes
	code, _, _ = runCLI([]string{"drive", "trash", "hello.txt", "--account", "alice@example.com", "--state-dir", stateDir, "--config-dir", stateDir}, opts)
	if code != apperr.ExitUsage {
		t.Fatalf("expected ExitUsage without --yes, got %d", code)
	}
	code, _, stderr = runCLI([]string{"drive", "trash", "hello.txt", "--yes", "--account", "alice@example.com", "--state-dir", stateDir, "--config-dir", stateDir}, opts)
	if code != apperr.ExitOK {
		t.Fatalf("drive trash exit=%d stderr=%s", code, stderr)
	}
}

func TestCalendarAndContactsCommands(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ca/allcollections":
			_, _ = w.Write([]byte(`{"Collection":[{"guid":"cal-1","title":"Work","color":"#ff0000"}]}`))
		case "/ca/events":
			_, _ = w.Write([]byte(`{"Event":[{"guid":"ev-1","pGuid":"cal-1","title":"Standup","duration":30}]}`))
		case "/co/startup":
			_, _ = w.Write([]byte(`{"prefToken":"p1","syncToken":"s1"}`))
		case "/co/contacts":
			_, _ = w.Write([]byte(`{"contacts":[{"contactId":"c1","firstName":"Bob","lastName":"Smith"}]}`))
		case "/co/mecard":
			// iCloud answers 400 without these, as it does for /co/startup.
			if r.URL.Query().Get("locale") == "" || r.URL.Query().Get("order") == "" {
				http.Error(w, "missing locale/order", http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte(`{"firstName":"Alice","lastName":"Example"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	stateDir := t.TempDir()
	seedDriveCalendarContactsSession(t, stateDir, "alice@example.com", now, srv.URL)
	eps := &auth.Endpoints{IDMSA: srv.URL, Auth: srv.URL + "/appleauth/auth", Home: srv.URL, Setup: srv.URL + "/setup/ws/1"}
	opts := app.Options{Now: func() time.Time { return now }, Endpoints: eps}

	// calendar list
	code, stdout, stderr := runCLI([]string{"calendar", "list", "--account", "alice@example.com", "--state-dir", stateDir, "--config-dir", stateDir}, opts)
	if code != apperr.ExitOK {
		t.Fatalf("calendar list exit=%d stderr=%s", code, stderr)
	}
	var cals []map[string]any
	if err := json.Unmarshal([]byte(stdout), &cals); err != nil || len(cals) != 1 || cals[0]["title"] != "Work" {
		t.Fatalf("unexpected calendar list stdout=%s", stdout)
	}

	// calendar events
	code, stdout, stderr = runCLI([]string{"calendar", "events", "--from", "2026-12-01", "--to", "2026-12-31", "--account", "alice@example.com", "--state-dir", stateDir, "--config-dir", stateDir}, opts)
	if code != apperr.ExitOK {
		t.Fatalf("calendar events exit=%d stderr=%s", code, stderr)
	}
	var evs []map[string]any
	if err := json.Unmarshal([]byte(stdout), &evs); err != nil || len(evs) != 1 || evs[0]["title"] != "Standup" {
		t.Fatalf("unexpected calendar events stdout=%s", stdout)
	}

	// contacts list & me
	code, stdout, stderr = runCLI([]string{"contacts", "list", "--account", "alice@example.com", "--state-dir", stateDir, "--config-dir", stateDir}, opts)
	if code != apperr.ExitOK {
		t.Fatalf("contacts list exit=%d stderr=%s", code, stderr)
	}
	var contacts []map[string]any
	if err := json.Unmarshal([]byte(stdout), &contacts); err != nil || len(contacts) != 1 || contacts[0]["firstName"] != "Bob" {
		t.Fatalf("unexpected contacts list stdout=%s", stdout)
	}

	code, stdout, stderr = runCLI([]string{"contacts", "me", "--account", "alice@example.com", "--state-dir", stateDir, "--config-dir", stateDir}, opts)
	if code != apperr.ExitOK {
		t.Fatalf("contacts me exit=%d stderr=%s", code, stderr)
	}
	var me map[string]any
	if err := json.Unmarshal([]byte(stdout), &me); err != nil || me["firstName"] != "Alice" {
		t.Fatalf("unexpected contacts me stdout=%s", stdout)
	}
}
