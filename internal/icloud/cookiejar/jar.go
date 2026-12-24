package cookiejar

import (
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

var reValidateToken = regexp.MustCompile(`\bt=([^:]+)`)

// Entry represents a single persisted HTTP cookie with full metadata.
type Entry struct {
	Name     string    `json:"name"`
	Value    string    `json:"value"`
	Domain   string    `json:"domain"`
	HostOnly bool      `json:"host_only"`
	Path     string    `json:"path"`
	Expires  time.Time `json:"expires,omitempty"`
	Secure   bool      `json:"secure,omitempty"`
	HttpOnly bool      `json:"http_only,omitempty"`
}

type cookieKey struct {
	domain string
	path   string
	name   string
}

// Jar implements http.CookieJar with persistence and iCloud trust-cookie inspection.
type Jar struct {
	mu      sync.RWMutex
	entries map[cookieKey]Entry
	now     func() time.Time
}

// New creates an empty persistent Jar.
func New() *Jar {
	return &Jar{
		entries: make(map[cookieKey]Entry),
		now:     time.Now,
	}
}

// SetNow overrides the clock for deterministic tests.
func (j *Jar) SetNow(fn func() time.Time) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if fn == nil {
		j.now = time.Now
	} else {
		j.now = fn
	}
}

// Load replaces jar contents with entries.
func (j *Jar) Load(entries []Entry) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.entries = make(map[cookieKey]Entry, len(entries))
	for _, e := range entries {
		e.Domain = normalizeDomain(e.Domain)
		if e.Path == "" {
			e.Path = "/"
		}
		k := cookieKey{domain: e.Domain, path: e.Path, name: e.Name}
		j.entries[k] = e
	}
}

// Snapshot returns a deterministic sorted slice of non-expired cookies.
func (j *Jar) Snapshot() []Entry {
	j.mu.RLock()
	defer j.mu.RUnlock()
	now := j.now()
	out := make([]Entry, 0, len(j.entries))
	for _, e := range j.entries {
		if !e.Expires.IsZero() && !e.Expires.After(now) {
			continue
		}
		out = append(out, e)
	}
	sort.Slice(out, func(i, k int) bool {
		if out[i].Domain != out[k].Domain {
			return out[i].Domain < out[k].Domain
		}
		if out[i].Path != out[k].Path {
			return out[i].Path < out[k].Path
		}
		return out[i].Name < out[k].Name
	})
	return out
}

// SetCookies implements http.CookieJar.
func (j *Jar) SetCookies(u *url.URL, cookies []*http.Cookie) {
	if u == nil || len(cookies) == 0 {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	now := j.now()
	reqHost := normalizeDomain(u.Hostname())

	for _, c := range cookies {
		if c.Name == "" {
			continue
		}
		domain := reqHost
		hostOnly := true
		if c.Domain != "" {
			d := normalizeDomain(c.Domain)
			if domainMatches(reqHost, d) {
				domain = d
				hostOnly = false
			} else {
				continue
			}
		}

		path := c.Path
		if path == "" || !strings.HasPrefix(path, "/") {
			path = defaultPath(u.Path)
		}

		var expires time.Time
		if c.MaxAge < 0 {
			expires = time.Unix(1, 0).UTC()
		} else if c.MaxAge > 0 {
			expires = now.Add(time.Duration(c.MaxAge) * time.Second).UTC()
		} else if !c.Expires.IsZero() {
			expires = c.Expires.UTC()
		}

		k := cookieKey{domain: domain, path: path, name: c.Name}
		if !expires.IsZero() && !expires.After(now) {
			delete(j.entries, k)
			continue
		}

		j.entries[k] = Entry{
			Name:     c.Name,
			Value:    c.Value,
			Domain:   domain,
			HostOnly: hostOnly,
			Path:     path,
			Expires:  expires,
			Secure:   c.Secure,
			HttpOnly: c.HttpOnly,
		}
	}
}

// Cookies implements http.CookieJar.
func (j *Jar) Cookies(u *url.URL) []*http.Cookie {
	if u == nil {
		return nil
	}
	j.mu.RLock()
	defer j.mu.RUnlock()
	now := j.now()
	reqHost := normalizeDomain(u.Hostname())
	reqPath := u.Path
	if reqPath == "" {
		reqPath = "/"
	}
	isHTTPS := strings.EqualFold(u.Scheme, "https")

	var matched []Entry
	for _, e := range j.entries {
		if !e.Expires.IsZero() && !e.Expires.After(now) {
			continue
		}
		if e.Secure && !isHTTPS {
			continue
		}
		if e.HostOnly {
			if reqHost != e.Domain {
				continue
			}
		} else if !domainMatches(reqHost, e.Domain) {
			continue
		}
		if !pathMatches(reqPath, e.Path) {
			continue
		}
		matched = append(matched, e)
	}

	sort.Slice(matched, func(i, k int) bool {
		if len(matched[i].Path) != len(matched[k].Path) {
			return len(matched[i].Path) > len(matched[k].Path)
		}
		return matched[i].Name < matched[k].Name
	})

	out := make([]*http.Cookie, len(matched))
	for i, e := range matched {
		out[i] = &http.Cookie{Name: e.Name, Value: e.Value}
	}
	return out
}

// IsSigninTrust reports whether e is an Apple idmsa DES... signin trust cookie.
func IsSigninTrust(e Entry) bool {
	if !strings.HasPrefix(e.Name, "DES") {
		return false
	}
	d := normalizeDomain(e.Domain)
	return d == "idmsa.apple.com" || strings.HasSuffix(d, ".idmsa.apple.com")
}

// CookiePresence reports whether a cookie exists and its optional expiration time.
type CookiePresence struct {
	Present   bool
	Expires   time.Time
	HasExpiry bool
}

// SigninTrustStatus reports presence and expiry of the DES... signin trust cookie.
func (j *Jar) SigninTrustStatus() CookiePresence {
	j.mu.RLock()
	defer j.mu.RUnlock()
	now := j.now()
	var best CookiePresence
	for _, e := range j.entries {
		if !IsSigninTrust(e) {
			continue
		}
		if !e.Expires.IsZero() && !e.Expires.After(now) {
			continue
		}
		if !best.Present || (!e.Expires.IsZero() && (!best.HasExpiry || e.Expires.After(best.Expires))) {
			best = CookiePresence{Present: true, Expires: e.Expires, HasExpiry: !e.Expires.IsZero()}
		}
	}
	return best
}

// SigninTrustExpiry returns the latest valid DES... cookie expiration.
func (j *Jar) SigninTrustExpiry() (time.Time, bool) {
	st := j.SigninTrustStatus()
	return st.Expires, st.Present && st.HasExpiry
}

// HSATrustStatus reports presence and expiry of X-APPLE-WEBAUTH-HSA-TRUST on icloud.com.
func (j *Jar) HSATrustStatus() CookiePresence {
	return j.statusByNames([]string{"X-APPLE-WEBAUTH-HSA-TRUST"}, "icloud.com")
}

// HSATrustExpiry returns the expiration of X-APPLE-WEBAUTH-HSA-TRUST on icloud.com.
func (j *Jar) HSATrustExpiry() (time.Time, bool) {
	st := j.HSATrustStatus()
	return st.Expires, st.Present && st.HasExpiry
}

// WebAuthStatus reports presence and expiry of X-APPLE-WEBAUTH-TOKEN / X-APPLE-DS-WEB-SESSION-TOKEN.
func (j *Jar) WebAuthStatus() CookiePresence {
	return j.statusByNames([]string{"X-APPLE-WEBAUTH-TOKEN", "X-APPLE-DS-WEB-SESSION-TOKEN"}, "icloud.com")
}

// WebAuthExpiry returns the expiration of X-APPLE-WEBAUTH-TOKEN / X-APPLE-DS-WEB-SESSION-TOKEN.
func (j *Jar) WebAuthExpiry() (time.Time, bool) {
	st := j.WebAuthStatus()
	return st.Expires, st.Present && st.HasExpiry
}

// WebAuthValidateToken extracts the "t=..." token from X-APPLE-WEBAUTH-VALIDATE (needed by iCloud Drive uploads).
func (j *Jar) WebAuthValidateToken() string {
	j.mu.RLock()
	defer j.mu.RUnlock()
	for _, e := range j.entries {
		if e.Name == "X-APPLE-WEBAUTH-VALIDATE" && e.Value != "" {
			if m := reValidateToken.FindStringSubmatch(e.Value); len(m) == 2 {
				return m[1]
			}
		}
	}
	return ""
}

// TrustDeadline returns the earlier expiration among DES... and X-APPLE-WEBAUTH-HSA-TRUST.
// ok is false when either cookie is missing or expired: without DES... the next sign-in needs 2FA,
// however long HSA-TRUST lasts. A cookie without an expiry (session cookie) does not limit the deadline.
func (j *Jar) TrustDeadline() (deadline time.Time, source string, ok bool) {
	desExp, hasDES := j.SigninTrustExpiry()
	hsaExp, hasHSA := j.HSATrustExpiry()
	if !j.SigninTrustStatus().Present || !j.HSATrustStatus().Present {
		return time.Time{}, "", false
	}
	switch {
	case hasDES && hasHSA:
		if !desExp.After(hsaExp) {
			return desExp, "des", true
		}
		return hsaExp, "hsa_trust", true
	case hasDES:
		return desExp, "des", true
	case hasHSA:
		return hsaExp, "hsa_trust", true
	default:
		return time.Time{}, "", false
	}
}

// ForgetSigninTrust removes all DES... cookies so the next login forces 2FA.
func (j *Jar) ForgetSigninTrust() int {
	j.mu.Lock()
	defer j.mu.Unlock()
	removed := 0
	for k, e := range j.entries {
		if IsSigninTrust(e) {
			delete(j.entries, k)
			removed++
		}
	}
	return removed
}

// KeepOnlyTrust removes all cookies except DES... and X-APPLE-WEBAUTH-HSA-TRUST.
func (j *Jar) KeepOnlyTrust() {
	j.mu.Lock()
	defer j.mu.Unlock()
	for k, e := range j.entries {
		if IsSigninTrust(e) {
			continue
		}
		if e.Name == "X-APPLE-WEBAUTH-HSA-TRUST" && domainSuffix(e.Domain, "icloud.com") {
			continue
		}
		delete(j.entries, k)
	}
}

func (j *Jar) statusByNames(names []string, suffix string) CookiePresence {
	j.mu.RLock()
	defer j.mu.RUnlock()
	now := j.now()
	var best CookiePresence
	for _, e := range j.entries {
		if !domainSuffix(e.Domain, suffix) {
			continue
		}
		match := false
		for _, n := range names {
			if e.Name == n {
				match = true
				break
			}
		}
		if !match {
			continue
		}
		if !e.Expires.IsZero() && !e.Expires.After(now) {
			continue
		}
		if !best.Present || (!e.Expires.IsZero() && (!best.HasExpiry || e.Expires.After(best.Expires))) {
			best = CookiePresence{Present: true, Expires: e.Expires, HasExpiry: !e.Expires.IsZero()}
		}
	}
	return best
}

func normalizeDomain(d string) string {
	return strings.TrimPrefix(strings.ToLower(strings.TrimSpace(d)), ".")
}

func domainSuffix(d, suffix string) bool {
	nd := normalizeDomain(d)
	return nd == suffix || strings.HasSuffix(nd, "."+suffix)
}

func domainMatches(host, domain string) bool {
	if host == domain {
		return true
	}
	return strings.HasSuffix(host, "."+domain)
}

func defaultPath(p string) string {
	if p == "" || !strings.HasPrefix(p, "/") {
		return "/"
	}
	idx := strings.LastIndexByte(p, '/')
	if idx <= 0 {
		return "/"
	}
	return p[:idx]
}

func pathMatches(reqPath, cookiePath string) bool {
	if reqPath == cookiePath {
		return true
	}
	if !strings.HasPrefix(reqPath, cookiePath) {
		return false
	}
	if strings.HasSuffix(cookiePath, "/") {
		return true
	}
	return len(reqPath) > len(cookiePath) && reqPath[len(cookiePath)] == '/'
}
