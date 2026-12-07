package session

import (
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/s8a-uk/icloud-cli/internal/apperr"
	"github.com/s8a-uk/icloud-cli/internal/icloud/cookiejar"
)

func TestStoreSaveLoadAndPermissions(t *testing.T) {
	stateDir := t.TempDir()
	store := NewStore(stateDir, "user@example.com")

	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	jar := cookiejar.New()
	jar.SetNow(func() time.Time { return now })
	jar.Load([]cookiejar.Entry{
		{Name: "DESabc", Value: "v1", Domain: "idmsa.apple.com", Path: "/", Expires: now.Add(30 * 24 * time.Hour)},
	})

	data := &Data{
		AccountName:  "user@example.com",
		SessionToken: "tok-123",
		TrustToken:   "trust-456",
	}

	if err := store.WithLock(2*time.Second, func() error {
		return store.Save(data, jar)
	}); err != nil {
		t.Fatalf("Save: %v", err)
	}

	loaded, loadedJar, existed, err := store.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !existed {
		t.Fatal("expected existed=true")
	}
	if loaded.SessionToken != "tok-123" || loaded.TrustToken != "trust-456" {
		t.Fatalf("unexpected loaded tokens: %+v", loaded)
	}
	loadedJar.SetNow(func() time.Time { return now })
	if _, ok := loadedJar.SigninTrustExpiry(); !ok {
		t.Fatal("expected DES cookie after reload")
	}

	if runtime.GOOS != "windows" {
		if err := os.Chmod(store.SessionPath(), 0o644); err != nil {
			t.Fatalf("chmod: %v", err)
		}
		_, _, _, err := store.Load()
		if err == nil {
			t.Fatal("expected error for 0644 session.json")
		}
		ae := apperr.As(err)
		if ae.ExitCode != apperr.ExitIntegrity {
			t.Fatalf("expected ExitIntegrity (%d), got %d", apperr.ExitIntegrity, ae.ExitCode)
		}
	}
}
