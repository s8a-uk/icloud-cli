package service

import (
	"context"
	"io"
	"time"

	"github.com/s8a-uk/icloud-cli/internal/apperr"
	"github.com/s8a-uk/icloud-cli/internal/config"
	"github.com/s8a-uk/icloud-cli/internal/icloud/auth"
	"github.com/s8a-uk/icloud-cli/internal/icloud/cookiejar"
	"github.com/s8a-uk/icloud-cli/internal/session"
)

const lockTimeout = 10 * time.Second

// PasswordProvider optionally supplies a password for Find My 450/421 re-authentication.
type PasswordProvider func() (config.Secret, bool, error)

// Config configures the shared application service layer used by both CLI and MCP.
type Config struct {
	StateDir      string
	ChinaMainland bool
	Timeout       time.Duration
	Endpoints     *auth.Endpoints
	Now           func() time.Time
	Stderr        io.Writer // optional; receives "note: ..." lines
}

// App provides shared iCloud use-cases with consistent session locking and 401/450 recovery.
type App struct {
	cfg Config
}

// New constructs an App service instance.
func New(cfg Config) *App {
	if cfg.Timeout <= 0 {
		cfg.Timeout = config.DefaultTimeout
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &App{cfg: cfg}
}

func (a *App) now() time.Time {
	return a.cfg.Now()
}

func (a *App) store(account string) *session.Store {
	return session.NewStore(a.cfg.StateDir, account)
}

func (a *App) newAuthClient(data *session.Data, jar *cookiejar.Jar) *auth.Client {
	eps := auth.DefaultEndpoints(a.cfg.ChinaMainland)
	if a.cfg.Endpoints != nil {
		eps = *a.cfg.Endpoints
	}
	c := auth.NewClient(data, jar, a.cfg.Timeout, eps)
	c.Now = a.now
	jar.SetNow(a.now)
	return c
}

// withSession acquires the account lock, loads the saved session, executes fn,
// retries once after /validate on a single 401/421, and atomically saves updated cookies/session.
func (a *App) withSession(ctx context.Context, account string, fn func(client *auth.Client) error) error {
	store := a.store(account)
	return store.WithLock(lockTimeout, func() error {
		data, jar, existed, err := store.Load()
		if err != nil {
			return err
		}
		if !existed || data.SessionToken == "" {
			return apperr.Auth("not_authenticated", "no saved session found; run 'icloud auth login' first", 0)
		}
		client := a.newAuthClient(data, jar)

		err = fn(client)
		if err == nil {
			return store.Save(data, jar)
		}

		ae := apperr.As(err)
		if ae.Code == "session_expired" {
			if _, valErr := client.Validate(ctx); valErr == nil {
				if retryErr := fn(client); retryErr == nil {
					return store.Save(data, jar)
				}
			}
		}
		return err
	})
}

// Heartbeat silently validates an existing session to keep web cookies warm (never triggers 2FA).
func (a *App) Heartbeat(ctx context.Context, account string) {
	if account == "" {
		return
	}
	store := a.store(account)
	_ = store.WithLock(lockTimeout, func() error {
		data, jar, existed, err := store.Load()
		if err != nil || !existed || data.SessionToken == "" {
			return nil
		}
		client := a.newAuthClient(data, jar)
		if _, err := client.Validate(ctx); err == nil {
			_ = store.Save(data, jar)
		}
		return nil
	})
}
