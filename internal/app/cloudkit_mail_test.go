package app_test

import (
	"encoding/base64"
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

func seedAllWS(t *testing.T, stateDir, account string, now time.Time, baseURL string) {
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
			"ckdatabasews": {URL: baseURL, Status: "active"},
			"mccgateway":   {URL: baseURL, Status: "active"},
		},
	}
	if err := store.Save(data, jar); err != nil {
		t.Fatalf("seedAllWS: %v", err)
	}
}

func TestRemindersNotesInvitesMailAndPhotosDownload(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	noteTitleB64 := base64.StdEncoding.EncodeToString([]byte("Shopping List"))
	photoNameB64 := base64.StdEncoding.EncodeToString([]byte("sunset.jpg"))

	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/database/1/com.apple.reminders/production/private/changes/zone":
			var req map[string]any
			_ = json.NewDecoder(r.Body).Decode(&req)
			zones, _ := req["zones"].([]any)
			z0, _ := zones[0].(map[string]any)
			drt, _ := z0["desiredRecordTypes"].([]any)
			if len(drt) > 0 && drt[0] == "List" {
				_, _ = w.Write([]byte(`{"zones":[{"records":[{"recordName":"list-1","recordType":"List","fields":{"Name":{"value":"Personal"}}}]}]}`))
			} else {
				_, _ = w.Write([]byte(`{"zones":[{"records":[{"recordName":"rem-1","recordType":"Reminder","fields":{"Title":{"value":"Buy milk"},"Completed":{"value":0}}}]}]}`))
			}
		case "/database/1/com.apple.notes/production/private/changes/zone":
			_, _ = w.Write([]byte(`{"zones":[{"records":[{"recordName":"fold-1","recordType":"Folder","fields":{"Title":{"value":"Notes"}}}]}]}`))
		case "/database/1/com.apple.notes/production/private/records/query":
			_, _ = w.Write([]byte(`{"records":[{"recordName":"note-1","recordType":"Note","fields":{"TitleEncrypted":{"value":"` + noteTitleB64 + `"}}}]}`))
		case "/database/1/com.apple.icloud.events/production/private/zones/list":
			_, _ = w.Write([]byte(`{"zones":[{"zoneID":{"zoneName":"_defaultZone"}},{"zoneID":{"zoneName":"evt-uuid-1","ownerRecordName":"_owner1"}}]}`))
		case "/database/1/com.apple.icloud.events/production/private/records/lookup":
			_, _ = w.Write([]byte(`{"records":[{"recordName":"EventDetails:evt-uuid-1","recordType":"EventDetails","fields":{"title":{"value":"Birthday Party"}}}]}`))
		case "/database/1/com.apple.photos.cloud/production/private/records/lookup":
			_, _ = w.Write([]byte(`{"records":[{"recordName":"img-1","recordType":"CPLMaster","fields":{"filenameEnc":{"value":"` + photoNameB64 + `"},"resOriginalRes":{"value":{"downloadURL":"` + srvURL + `/photo-blob/img-1"}}}}]}`))
		case "/photo-blob/img-1":
			_, _ = w.Write([]byte("JPEGDATA"))
		case "/mailws2/v1/geqs/query":
			var q map[string]any
			if r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&q) != nil || q["domain"] != "mailbox" {
				http.Error(w, "bad folder query", http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte(`{"domainObjects":[{"identifier":"mb-1","name":"INBOX","uidValidity":7,"messageCount":1}]}`))
		case "/mailws2/v1/message/list":
			var q struct {
				Domain    string `json:"domain"`
				Predicate struct {
					Value string           `json:"value"`
					And   []map[string]any `json:"and"`
				} `json:"predicate"`
			}
			if r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&q) != nil || q.Domain != "email" || q.Predicate.Value != "mb-1" {
				http.Error(w, "bad message query", http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte(`{"domainObjects":[{"identifier":"m-1","uid":3,"mboxRef":{"id":"mb-1"},"subject":"Welcome","from":"apple@example.com","stateInternalDate":1796649343.5,"rfc822Size":1200,"parts":[{"partId":"1","contentType":"text/plain"},{"partId":"2","contentType":"application/pdf","attach":true}]}]}`))
		case "/mailws2/v1/message/get":
			var q struct {
				UID            string   `json:"uid"`
				Parts          []string `json:"parts"`
				DontMarkAsRead bool     `json:"dontMarkAsRead"`
				SessionHeaders struct {
					Folder string `json:"folder"`
				} `json:"sessionHeaders"`
			}
			// Must not mark the message read, and must ask only for text parts.
			if json.NewDecoder(r.Body).Decode(&q) != nil || q.UID != "3" || !q.DontMarkAsRead || len(q.Parts) != 1 || q.Parts[0] != "1" || q.SessionHeaders.Folder != "INBOX" {
				http.Error(w, "bad body request", http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte(`{"guid":"m-1","longHeader":"Subject: Welcome","contentType":"text/plain","parts":[{"guid":"1","content":"Hello!"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	stateDir := t.TempDir()
	seedAllWS(t, stateDir, "alice@example.com", now, srv.URL)
	eps := &auth.Endpoints{IDMSA: srv.URL, Auth: srv.URL + "/appleauth/auth", Home: srv.URL, Setup: srv.URL + "/setup/ws/1"}
	opts := app.Options{Now: func() time.Time { return now }, Endpoints: eps}
	common := []string{"--account", "alice@example.com", "--state-dir", stateDir, "--config-dir", stateDir}

	// reminders lists & list
	code, stdout, stderr := runCLI(append([]string{"reminders", "lists"}, common...), opts)
	if code != apperr.ExitOK {
		t.Fatalf("reminders lists exit=%d stderr=%s", code, stderr)
	}
	var rLists []map[string]any
	if err := json.Unmarshal([]byte(stdout), &rLists); err != nil || len(rLists) != 1 || rLists[0]["name"] != "Personal" {
		t.Fatalf("unexpected reminders lists: %s", stdout)
	}
	code, stdout, stderr = runCLI(append([]string{"reminders", "list"}, common...), opts)
	if code != apperr.ExitOK {
		t.Fatalf("reminders list exit=%d stderr=%s", code, stderr)
	}
	var rItems []map[string]any
	if err := json.Unmarshal([]byte(stdout), &rItems); err != nil || len(rItems) != 1 || rItems[0]["title"] != "Buy milk" {
		t.Fatalf("unexpected reminders list: %s", stdout)
	}

	// notes folders & list
	code, _, stderr = runCLI(append([]string{"notes", "folders"}, common...), opts)
	if code != apperr.ExitOK {
		t.Fatalf("notes folders exit=%d stderr=%s", code, stderr)
	}
	code, stdout, stderr = runCLI(append([]string{"notes", "list"}, common...), opts)
	if code != apperr.ExitOK {
		t.Fatalf("notes list exit=%d stderr=%s", code, stderr)
	}
	var notes []map[string]any
	if err := json.Unmarshal([]byte(stdout), &notes); err != nil || len(notes) != 1 || notes[0]["title"] != "Shopping List" {
		t.Fatalf("unexpected notes list: %s", stdout)
	}

	// invites list
	code, stdout, stderr = runCLI(append([]string{"invites", "list"}, common...), opts)
	if code != apperr.ExitOK {
		t.Fatalf("invites list exit=%d stderr=%s", code, stderr)
	}
	var invites []map[string]any
	if err := json.Unmarshal([]byte(stdout), &invites); err != nil || len(invites) != 1 || invites[0]["title"] != "Birthday Party" {
		t.Fatalf("unexpected invites list: %s", stdout)
	}

	// photos download
	outPhoto := filepath.Join(t.TempDir(), "sunset.jpg")
	code, _, stderr = runCLI(append([]string{"photos", "download", "img-1", "--out", outPhoto}, common...), opts)
	if code != apperr.ExitOK {
		t.Fatalf("photos download exit=%d stderr=%s", code, stderr)
	}
	got, err := os.ReadFile(outPhoto)
	if err != nil || string(got) != "JPEGDATA" {
		t.Fatalf("unexpected downloaded photo content=%q err=%v", string(got), err)
	}

	// mail folders, list, get
	code, _, stderr = runCLI(append([]string{"mail", "folders"}, common...), opts)
	if code != apperr.ExitOK {
		t.Fatalf("mail folders exit=%d stderr=%s", code, stderr)
	}
	code, _, stderr = runCLI(append([]string{"mail", "list", "--folder", "INBOX"}, common...), opts)
	if code != apperr.ExitOK {
		t.Fatalf("mail list exit=%d stderr=%s", code, stderr)
	}
	code, stdout, stderr = runCLI(append([]string{"mail", "get", "m-1"}, common...), opts)
	if code != apperr.ExitOK {
		t.Fatalf("mail get exit=%d stderr=%s", code, stderr)
	}
	var msg struct {
		Subject string `json:"subject"`
		Date    string `json:"date"`
		Parts   []struct {
			Content string `json:"content"`
		} `json:"parts"`
	}
	if err := json.Unmarshal([]byte(stdout), &msg); err != nil || msg.Subject != "Welcome" || msg.Date != "2026-12-07T13:15:43Z" || len(msg.Parts) != 1 || msg.Parts[0].Content != "Hello!" {
		t.Fatalf("unexpected mail get: %s", stdout)
	}
	code, _, _ = runCLI(append([]string{"mail", "list", "--folder", "Nope"}, common...), opts)
	if code != apperr.ExitNotFound {
		t.Fatalf("expected ExitNotFound for unknown mail folder, got %d", code)
	}
}
