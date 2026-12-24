package cookiejar

import (
	"net/http"
	"net/url"
	"testing"
	"time"
)

func TestTrustDeadlineUsesEarlierOfDESAndHSA(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	jar := New()
	jar.SetNow(func() time.Time { return now })

	desExp := now.Add(30 * 24 * time.Hour)
	hsaExp := now.Add(90 * 24 * time.Hour)

	idmsaURL, _ := url.Parse("https://idmsa.apple.com/appleauth/auth/2sv/trust")
	icloudURL, _ := url.Parse("https://setup.icloud.com/setup/ws/1/accountLogin")

	jar.SetCookies(idmsaURL, []*http.Cookie{
		{Name: "DESabcdef123456", Value: "secret-des", Domain: "idmsa.apple.com", Path: "/", Expires: desExp, Secure: true},
	})
	jar.SetCookies(icloudURL, []*http.Cookie{
		{Name: "X-APPLE-WEBAUTH-HSA-TRUST", Value: "secret-hsa", Domain: ".icloud.com", Path: "/", Expires: hsaExp, Secure: true},
		{Name: "X-APPLE-WEBAUTH-TOKEN", Value: "secret-web", Domain: ".icloud.com", Path: "/", Expires: now.Add(30 * 24 * time.Hour), Secure: true},
	})

	dl, src, ok := jar.TrustDeadline()
	if !ok {
		t.Fatal("expected TrustDeadline ok=true")
	}
	if src != "des" {
		t.Fatalf("expected source 'des', got %q", src)
	}
	if !dl.Equal(desExp) {
		t.Fatalf("expected deadline %v, got %v", desExp, dl)
	}

	// ForgetSigninTrust removes DES... only; HSA-TRUST alone is not a trust deadline.
	removed := jar.ForgetSigninTrust()
	if removed != 1 {
		t.Fatalf("expected 1 DES cookie removed, got %d", removed)
	}
	if _, ok := jar.SigninTrustExpiry(); ok {
		t.Fatal("expected SigninTrustExpiry ok=false after ForgetSigninTrust")
	}
	if dl2, src2, ok := jar.TrustDeadline(); ok {
		t.Fatalf("expected ok=false without DES..., got dl=%v src=%q", dl2, src2)
	}

	// An expired DES... or a missing HSA-TRUST also means no deadline.
	for name, entries := range map[string][]Entry{
		"expired DES": {
			{Name: "DES1", Value: "v", Domain: "idmsa.apple.com", Path: "/", Expires: now},
			{Name: "X-APPLE-WEBAUTH-HSA-TRUST", Value: "v", Domain: "icloud.com", Path: "/", Expires: hsaExp},
		},
		"missing HSA-TRUST": {
			{Name: "DES1", Value: "v", Domain: "idmsa.apple.com", Path: "/", Expires: desExp},
		},
	} {
		j := New()
		j.SetNow(func() time.Time { return now })
		j.Load(entries)
		if dl, src, ok := j.TrustDeadline(); ok {
			t.Fatalf("%s: expected ok=false, got dl=%v src=%q", name, dl, src)
		}
	}

	// Session-scoped HSA-TRUST (no expiry) + DES... with expiry -> DES... is reported.
	jar2 := New()
	jar2.SetNow(func() time.Time { return now })
	jar2.Load([]Entry{
		{Name: "DES999", Value: "v1", Domain: "idmsa.apple.com", Path: "/", Expires: desExp},
		{Name: "X-APPLE-WEBAUTH-HSA-TRUST", Value: "v2", Domain: "icloud.com", Path: "/"},
	})
	if !jar2.HSATrustStatus().Present || jar2.HSATrustStatus().HasExpiry {
		t.Fatalf("expected session-scoped HSA-TRUST present=true hasExpiry=false, got %+v", jar2.HSATrustStatus())
	}
	dl3, src3, ok3 := jar2.TrustDeadline()
	if !ok3 || src3 != "des" || !dl3.Equal(desExp) {
		t.Fatalf("expected DES deadline with session-scoped HSA-TRUST, got dl=%v src=%q ok=%v", dl3, src3, ok3)
	}
}

func TestKeepOnlyTrust(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	jar := New()
	jar.SetNow(func() time.Time { return now })
	jar.Load([]Entry{
		{Name: "DES123", Value: "v1", Domain: "idmsa.apple.com", Path: "/", Expires: now.Add(24 * time.Hour)},
		{Name: "X-APPLE-WEBAUTH-HSA-TRUST", Value: "v2", Domain: "icloud.com", Path: "/", Expires: now.Add(24 * time.Hour)},
		{Name: "X-APPLE-WEBAUTH-TOKEN", Value: "v3", Domain: "icloud.com", Path: "/", Expires: now.Add(24 * time.Hour)},
	})

	jar.KeepOnlyTrust()
	snap := jar.Snapshot()
	if len(snap) != 2 {
		t.Fatalf("expected 2 trust cookies, got %d", len(snap))
	}
	if _, ok := jar.WebAuthExpiry(); ok {
		t.Fatal("expected webauth token to be cleared")
	}
}
