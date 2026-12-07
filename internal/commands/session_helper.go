package commands

import (
	"context"
	"os"
	"path/filepath"

	"github.com/s8a-uk/icloud-cli/internal/apperr"
	"github.com/s8a-uk/icloud-cli/internal/cli"
	"github.com/s8a-uk/icloud-cli/internal/icloud/auth"
	"github.com/s8a-uk/icloud-cli/internal/session"
)

// withSessionLock loads the account session under lock, runs fn, and retries once after
// /validate if fn returns a single 401/421 session_expired error.
func withSessionLock(ctx context.Context, inv *cli.Invocation, fn func(client *auth.Client) error) error {
	rt := getRuntime(inv)
	paths, cfg, err := rt.resolvePaths(inv)
	if err != nil {
		return err
	}
	account, err := rt.resolveAccount(inv, cfg)
	if err != nil {
		return err
	}

	store := session.NewStore(paths.StateDir, account)
	return store.WithLock(lockTimeout, func() error {
		data, jar, existed, err := store.Load()
		if err != nil {
			return err
		}
		if !existed {
			return apperr.Auth("not_authenticated", "no saved session found; run 'icloud auth login' first", 0)
		}
		client, err := rt.newAuthClient(inv, cfg, data, jar)
		if err != nil {
			return err
		}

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

func downloadAtomic(outPath string, writeFn func(f *os.File) (int64, error)) (int64, error) {
	dir := filepath.Dir(outPath)
	tmp, err := os.CreateTemp(dir, ".icloud-dl-*.tmp")
	if err != nil {
		return 0, apperr.Internal(err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	n, err := writeFn(tmp)
	if err != nil {
		_ = tmp.Close()
		return 0, err
	}
	if err := tmp.Close(); err != nil {
		return 0, apperr.Internal(err)
	}
	if err := os.Rename(tmpName, outPath); err != nil {
		return 0, apperr.Internal(err)
	}
	cleanup = false
	return n, nil
}

// checkOverwrite refuses to replace an existing local file unless force is set.
func checkOverwrite(path string, force bool) error {
	if force {
		return nil
	}
	if _, err := os.Lstat(path); err == nil {
		return apperr.Usage("output_exists", "output file already exists: "+path).WithHint("pass --force to overwrite, or choose another path with --out")
	} else if !os.IsNotExist(err) {
		return apperr.Internal(err)
	}
	return nil
}
