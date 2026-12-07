package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/s8a-uk/icloud-cli/internal/apperr"
)

const (
	AppName        = "icloud-cli"
	DefaultTimeout = 30 * time.Second
)

// FileConfig stores non-secret user preferences in config.json.
type FileConfig struct {
	DefaultAccount string `json:"default_account,omitempty"`
	ChinaMainland  bool   `json:"china_mainland,omitempty"`
	TimeoutSeconds int    `json:"timeout_seconds,omitempty"`
}

// Paths resolves XDG-compliant config and state directories.
type Paths struct {
	ConfigDir string
	StateDir  string
}

// ResolvePaths computes config and state directories from overrides, XDG env vars, or HOME.
func ResolvePaths(configOverride, stateOverride string) (Paths, error) {
	home, err := os.UserHomeDir()
	if err != nil && (configOverride == "" || stateOverride == "") {
		return Paths{}, apperr.Internal(err)
	}

	cfgDir := configOverride
	if cfgDir == "" {
		if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
			cfgDir = filepath.Join(xdg, AppName)
		} else {
			cfgDir = filepath.Join(home, ".config", AppName)
		}
	}

	stateDir := stateOverride
	if stateDir == "" {
		if xdg := os.Getenv("XDG_STATE_HOME"); xdg != "" {
			stateDir = filepath.Join(xdg, AppName)
		} else {
			stateDir = filepath.Join(home, ".local", "state", AppName)
		}
	}

	return Paths{ConfigDir: cfgDir, StateDir: stateDir}, nil
}

// ConfigFile returns the path to config.json.
func (p Paths) ConfigFile() string {
	return filepath.Join(p.ConfigDir, "config.json")
}

// LoadFileConfig reads config.json if it exists. Missing file returns zero FileConfig.
func LoadFileConfig(path string) (FileConfig, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return FileConfig{}, nil
		}
		return FileConfig{}, apperr.Internal(err)
	}
	var cfg FileConfig
	if err := json.Unmarshal(b, &cfg); err != nil {
		return FileConfig{}, apperr.Integrity("invalid_config", "failed to parse config.json", err)
	}
	return cfg, nil
}

// SaveFileConfig writes config.json atomically with 0600 permissions.
func SaveFileConfig(path string, cfg FileConfig) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return apperr.Internal(err)
	}
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return apperr.Internal(err)
	}
	b = append(b, '\n')

	tmp, err := os.CreateTemp(dir, ".config-*.tmp")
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
	if _, err := tmp.Write(b); err != nil {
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

// ReadSecretFile reads a secret from a file, verifying strict 0600 permissions on Unix.
func ReadSecretFile(path string) (Secret, error) {
	if err := CheckPrivateFilePerm(path); err != nil {
		return Secret{}, err
	}
	b, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Secret{}, apperr.NotFound("secret_file_not_found", "password file not found: "+path)
		}
		return Secret{}, apperr.Internal(err)
	}
	val := strings.TrimRight(string(b), "\r\n")
	if val == "" {
		return Secret{}, apperr.Usage("empty_password", "password file is empty")
	}
	return NewSecret(val), nil
}
