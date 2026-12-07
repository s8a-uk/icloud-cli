package app_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/s8a-uk/icloud-cli/internal/app"
	"github.com/s8a-uk/icloud-cli/internal/apperr"
	"github.com/s8a-uk/icloud-cli/internal/icloud/auth"
)

func TestConfigSetAndShow(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	// ICLOUD_ACCOUNT outranks config.json; a value inherited from the developer's shell must not leak in.
	t.Setenv("ICLOUD_ACCOUNT", "")
	cfgDir := t.TempDir()
	stateDir := t.TempDir()
	opts := app.Options{Now: func() time.Time { return now }}

	// config set default-account
	code, _, stderr := runCLI([]string{"config", "set", "--default-account", "alice@example.com", "--timeout-seconds", "45", "--config-dir", cfgDir, "--state-dir", stateDir}, opts)
	if code != apperr.ExitOK {
		t.Fatalf("config set exit=%d stderr=%s", code, stderr)
	}

	// config show
	code, stdout, stderr := runCLI([]string{"config", "show", "--config-dir", cfgDir, "--state-dir", stateDir}, opts)
	if code != apperr.ExitOK {
		t.Fatalf("config show exit=%d stderr=%s", code, stderr)
	}
	var shown map[string]any
	if err := json.Unmarshal([]byte(stdout), &shown); err != nil || shown["default_account"] != "alice@example.com" {
		t.Fatalf("unexpected config show stdout=%s", stdout)
	}

	// auth status without --account uses default_account from config.json
	code, stdout, stderr = runCLI([]string{"auth", "status", "--config-dir", cfgDir, "--state-dir", stateDir}, opts)
	if code != apperr.ExitOK {
		t.Fatalf("auth status exit=%d stderr=%s", code, stderr)
	}
	var st map[string]any
	if err := json.Unmarshal([]byte(stdout), &st); err != nil || st["account"] != "alice@example.com" {
		t.Fatalf("unexpected auth status stdout=%s", stdout)
	}
}

func TestDriveUploadCommand(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/retrieveItemDetailsInFolders":
			_, _ = w.Write([]byte(`[{"drivewsid":"FOLDER::com.apple.CloudDocs::root","docwsid":"root","zone":"com.apple.CloudDocs","name":"root","type":"FOLDER","items":[]}]`))
		case "/ws/com.apple.CloudDocs/upload/web":
			_, _ = w.Write([]byte(`[{"document_id":"doc-new-1","url":"` + srvURL + `/upload-target"}]`))
		case "/upload-target":
			// The streamed multipart body must carry the exact file bytes and a correct Content-Length.
			f, _, err := r.FormFile("report.txt")
			if err != nil || r.ContentLength <= 0 {
				http.Error(w, "bad multipart", http.StatusBadRequest)
				return
			}
			body, _ := io.ReadAll(f)
			if string(body) != "hello upload" {
				http.Error(w, "bad content", http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte(`{"singleFile":{"fileChecksum":"sig1","wrappingKey":"wk1","referenceChecksum":"ref1"}}`))
		case "/ws/com.apple.CloudDocs/update/documents":
			_, _ = w.Write([]byte(`{"status":"OK"}`))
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

	localFile := filepath.Join(t.TempDir(), "report.txt")
	if err := os.WriteFile(localFile, []byte("hello upload"), 0o600); err != nil {
		t.Fatal(err)
	}

	code, stdout, stderr := runCLI([]string{"drive", "upload", localFile, "/", "--account", "alice@example.com", "--state-dir", stateDir, "--config-dir", stateDir}, opts)
	if code != apperr.ExitOK {
		t.Fatalf("drive upload exit=%d stderr=%s", code, stderr)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(stdout), &out); err != nil || out["document_id"] != "doc-new-1" || out["bytes"] != float64(12) {
		t.Fatalf("unexpected upload stdout=%s err=%v", stdout, err)
	}
}
