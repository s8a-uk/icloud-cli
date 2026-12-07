package session

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/s8a-uk/icloud-cli/internal/apperr"
	"github.com/s8a-uk/icloud-cli/internal/config"
	"github.com/s8a-uk/icloud-cli/internal/icloud/cookiejar"
)

const SchemaVersion = 1

// WebserviceEndpoint holds one entry from Apple's webservices map.
type WebserviceEndpoint struct {
	URL    string `json:"url"`
	Status string `json:"status,omitempty"`
}

// Data holds persisted iCloud session state (stored with 0600 permissions).
type Data struct {
	SchemaVersion   int                           `json:"schema_version"`
	AccountName     string                        `json:"account_name"`
	DSID            string                        `json:"dsid,omitempty"`
	ChinaMainland   bool                          `json:"china_mainland,omitempty"`
	ClientID        string                        `json:"client_id"`
	SessionID       string                        `json:"session_id,omitempty"`
	SCNT            string                        `json:"scnt,omitempty"`
	SessionToken    string                        `json:"session_token,omitempty"`
	TrustToken      string                        `json:"trust_token,omitempty"`
	TrustEligible   string                        `json:"trust_eligible,omitempty"`
	AccountCountry  string                        `json:"account_country,omitempty"`
	AuthAttributes  string                        `json:"auth_attributes,omitempty"`
	GrantCode       string                        `json:"grant_code,omitempty"`
	AppleRscd       string                        `json:"apple_rscd,omitempty"`
	AppleErcd       string                        `json:"apple_ercd,omitempty"`
	LastValidatedAt time.Time                     `json:"last_validated_at,omitempty"`
	LastTrustedAt   time.Time                     `json:"last_trusted_at,omitempty"`
	Webservices     map[string]WebserviceEndpoint `json:"webservices,omitempty"`
}

// TrustTokenPrefix12 returns the first 12 hex characters of SHA-256(TrustToken).
func (d *Data) TrustTokenPrefix12() string {
	return config.NewSecret(d.TrustToken).SHA256Prefix12()
}

// Store manages locked, atomic persistence for a single Apple ID account.
type Store struct {
	accountName string
	dir         string
}

// NewStore returns a Store rooted under stateDir/accounts/<hash>.
func NewStore(stateDir, accountName string) *Store {
	sum := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(accountName))))
	key := hex.EncodeToString(sum[:])[:16]
	return &Store{
		accountName: accountName,
		dir:         filepath.Join(stateDir, "accounts", key),
	}
}

// Dir returns the account state directory path.
func (s *Store) Dir() string         { return s.dir }
func (s *Store) SessionPath() string { return filepath.Join(s.dir, "session.json") }
func (s *Store) CookiesPath() string { return filepath.Join(s.dir, "cookies.json") }
func (s *Store) LockPath() string    { return filepath.Join(s.dir, "lock") }

// WithLock acquires an exclusive file lock for this account and invokes fn.
func (s *Store) WithLock(timeout time.Duration, fn func() error) error {
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return apperr.Internal(err)
	}
	f, err := os.OpenFile(s.LockPath(), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return apperr.Internal(err)
	}
	defer f.Close()

	if err := acquireLock(f, timeout); err != nil {
		return err
	}
	defer releaseLock(f)

	return fn()
}

// Load reads session.json and cookies.json into Data and Jar.
// If files do not exist yet, it initializes empty state with a fresh ClientID.
func (s *Store) Load() (*Data, *cookiejar.Jar, bool, error) {
	if err := config.CheckPrivateFilePerm(s.SessionPath()); err != nil {
		return nil, nil, false, err
	}
	if err := config.CheckPrivateFilePerm(s.CookiesPath()); err != nil {
		return nil, nil, false, err
	}

	jar := cookiejar.New()
	var data Data
	existed := false

	sb, err := os.ReadFile(s.SessionPath())
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return nil, nil, false, apperr.Internal(err)
		}
		data = Data{
			SchemaVersion: SchemaVersion,
			AccountName:   s.accountName,
			ClientID:      newClientID(),
		}
	} else {
		if err := json.Unmarshal(sb, &data); err != nil {
			return nil, nil, false, apperr.Integrity("corrupt_session", "failed to parse session.json", err)
		}
		if data.ClientID == "" {
			data.ClientID = newClientID()
		}
		if data.AccountName == "" {
			data.AccountName = s.accountName
		}
		existed = true
	}

	cb, err := os.ReadFile(s.CookiesPath())
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return nil, nil, false, apperr.Internal(err)
		}
	} else {
		var entries []cookiejar.Entry
		if err := json.Unmarshal(cb, &entries); err != nil {
			return nil, nil, false, apperr.Integrity("corrupt_cookies", "failed to parse cookies.json", err)
		}
		jar.Load(entries)
	}

	return &data, jar, existed, nil
}

// Save atomically persists session.json and cookies.json with 0600 permissions.
func (s *Store) Save(data *Data, jar *cookiejar.Jar) error {
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return apperr.Internal(err)
	}
	data.SchemaVersion = SchemaVersion
	if data.ClientID == "" {
		data.ClientID = newClientID()
	}

	sb, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return apperr.Internal(err)
	}
	sb = append(sb, '\n')
	if err := writeAtomic0600(s.SessionPath(), sb); err != nil {
		return err
	}

	entries := jar.Snapshot()
	cb, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		return apperr.Internal(err)
	}
	cb = append(cb, '\n')
	return writeAtomic0600(s.CookiesPath(), cb)
}

// Clear removes session.json and cookies.json (or preserves trust cookies when keepTrust is true).
func (s *Store) Clear(keepTrust bool) error {
	if !keepTrust {
		for _, p := range []string{s.SessionPath(), s.CookiesPath()} {
			if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
				return apperr.Internal(err)
			}
		}
		return nil
	}

	data, jar, existed, err := s.Load()
	if err != nil {
		return err
	}
	if !existed {
		return nil
	}
	jar.KeepOnlyTrust()
	kept := &Data{
		SchemaVersion: SchemaVersion,
		AccountName:   data.AccountName,
		ChinaMainland: data.ChinaMainland,
		ClientID:      data.ClientID,
		TrustToken:    data.TrustToken,
		LastTrustedAt: data.LastTrustedAt,
	}
	return s.Save(kept, jar)
}

func writeAtomic0600(path string, content []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return apperr.Internal(err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return apperr.Internal(err)
	}
	if _, err := tmp.Write(content); err != nil {
		_ = tmp.Close()
		return apperr.Internal(err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return apperr.Internal(err)
	}
	if err := tmp.Close(); err != nil {
		return apperr.Internal(err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return apperr.Internal(err)
	}
	cleanup = false
	return nil
}

func newClientID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("auth-%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
