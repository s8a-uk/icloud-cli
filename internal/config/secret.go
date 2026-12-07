package config

import (
	"crypto/sha256"
	"encoding/hex"
)

// Secret wraps a sensitive string so it is never accidentally formatted or serialized.
type Secret struct {
	value string
}

// NewSecret wraps v as a Secret.
func NewSecret(v string) Secret {
	return Secret{value: v}
}

// Reveal returns the underlying sensitive value.
// Call this only when constructing an auth request or persisting an 0600 file.
func (s Secret) Reveal() string {
	return s.value
}

// IsEmpty reports whether the secret has no value.
func (s Secret) IsEmpty() bool {
	return s.value == ""
}

// String always masks the secret.
func (s Secret) String() string {
	if s.value == "" {
		return ""
	}
	return "***"
}

// GoString always masks the secret.
func (s Secret) GoString() string {
	if s.value == "" {
		return "config.Secret()"
	}
	return "config.Secret(***)"
}

// MarshalText always masks the secret.
func (s Secret) MarshalText() ([]byte, error) {
	if s.value == "" {
		return nil, nil
	}
	return []byte("***"), nil
}

// SHA256Prefix12 returns the first 12 lowercase hex characters of SHA-256(value),
// safe for diagnostics and status output without leaking the token itself.
func (s Secret) SHA256Prefix12() string {
	if s.value == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(s.value))
	return hex.EncodeToString(sum[:])[:12]
}
