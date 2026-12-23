package commands

import (
	"bufio"
	"io"
	"os"
	"strings"
	"time"

	"github.com/s8a-uk/icloud-cli/internal/apperr"
	"github.com/s8a-uk/icloud-cli/internal/cli"
	"github.com/s8a-uk/icloud-cli/internal/config"
	"github.com/s8a-uk/icloud-cli/internal/icloud/auth"
	"github.com/s8a-uk/icloud-cli/internal/icloud/cookiejar"
	"github.com/s8a-uk/icloud-cli/internal/service"
	"github.com/s8a-uk/icloud-cli/internal/session"
	"github.com/s8a-uk/icloud-cli/internal/validate"
)

// Runtime carries I/O streams, resolved settings, and test hooks for command handlers.
type Runtime struct {
	Stdin        io.Reader
	Stdout       io.Writer
	Stderr       io.Writer
	IsTTY        bool
	ReadPassword func(prompt string) (config.Secret, error)
	Now          func() time.Time
	Endpoints    *auth.Endpoints // optional override for tests
	Root         *cli.Command
}

func getRuntime(inv *cli.Invocation) *Runtime {
	rt, _ := inv.Env.(*Runtime)
	return rt
}

func (rt *Runtime) now() time.Time {
	if rt != nil && rt.Now != nil {
		return rt.Now()
	}
	return time.Now()
}

func (rt *Runtime) resolvePaths(inv *cli.Invocation) (config.Paths, config.FileConfig, error) {
	paths, err := config.ResolvePaths(inv.String("config-dir"), inv.String("state-dir"))
	if err != nil {
		return config.Paths{}, config.FileConfig{}, err
	}
	cfg, err := config.LoadFileConfig(paths.ConfigFile())
	if err != nil {
		return config.Paths{}, config.FileConfig{}, err
	}
	return paths, cfg, nil
}

func (rt *Runtime) resolveAccount(inv *cli.Invocation, cfg config.FileConfig) (string, error) {
	acc := inv.String("account")
	if acc == "" {
		acc = os.Getenv("ICLOUD_ACCOUNT")
	}
	if acc == "" {
		acc = cfg.DefaultAccount
	}
	if err := validate.AppleID(acc); err != nil {
		return "", err
	}
	return acc, nil
}

func (rt *Runtime) resolveTimeout(inv *cli.Invocation, cfg config.FileConfig) (time.Duration, error) {
	if raw := inv.String("timeout"); raw != "" {
		return validate.Duration(raw)
	}
	if cfg.TimeoutSeconds > 0 {
		return time.Duration(cfg.TimeoutSeconds) * time.Second, nil
	}
	return config.DefaultTimeout, nil
}

func (rt *Runtime) endpoints(inv *cli.Invocation, cfg config.FileConfig) auth.Endpoints {
	if rt.Endpoints != nil {
		return *rt.Endpoints
	}
	china := inv.Bool("china-mainland") || cfg.ChinaMainland
	return auth.DefaultEndpoints(china)
}

func (rt *Runtime) resolveService(inv *cli.Invocation) (*service.App, string, error) {
	paths, cfg, err := rt.resolvePaths(inv)
	if err != nil {
		return nil, "", err
	}
	account, err := rt.resolveAccount(inv, cfg)
	if err != nil {
		return nil, "", err
	}
	timeout, err := rt.resolveTimeout(inv, cfg)
	if err != nil {
		return nil, "", err
	}
	svc := service.New(service.Config{
		StateDir:      paths.StateDir,
		ChinaMainland: inv.Bool("china-mainland") || cfg.ChinaMainland,
		Timeout:       timeout,
		Endpoints:     rt.Endpoints,
		Now:           rt.now,
		Stderr:        rt.Stderr,
	})
	return svc, account, nil
}

func (rt *Runtime) newAuthClient(inv *cli.Invocation, cfg config.FileConfig, data *session.Data, jar *cookiejar.Jar) (*auth.Client, error) {
	timeout, err := rt.resolveTimeout(inv, cfg)
	if err != nil {
		return nil, err
	}
	c := auth.NewClient(data, jar, timeout, rt.endpoints(inv, cfg))
	c.Now = rt.now
	jar.SetNow(rt.now)
	return c, nil
}

func (rt *Runtime) resolvePassword(inv *cli.Invocation) (config.Secret, error) {
	if pFile := inv.String("password-file"); pFile != "" {
		return config.ReadSecretFile(pFile)
	}
	if pFile := os.Getenv("ICLOUD_PASSWORD_FILE"); pFile != "" {
		return config.ReadSecretFile(pFile)
	}
	if inv.Bool("password-stdin") {
		val, err := rt.readStdinLine()
		if err != nil {
			return config.Secret{}, err
		}
		if val == "" {
			return config.Secret{}, apperr.Usage("empty_password", "password from stdin is empty")
		}
		return config.NewSecret(val), nil
	}
	if envPw := os.Getenv("ICLOUD_PASSWORD"); envPw != "" {
		return config.NewSecret(envPw), nil
	}
	if inv.Bool("no-prompt") || !rt.IsTTY {
		return config.Secret{}, apperr.Usage("missing_password", "password required in non-interactive mode (--password-file, ICLOUD_PASSWORD_FILE, --password-stdin, or ICLOUD_PASSWORD)")
	}
	if rt.ReadPassword != nil {
		return rt.ReadPassword("Apple ID password: ")
	}
	return config.Secret{}, apperr.Usage("missing_password", "cannot prompt for password without a terminal")
}

// readStdinLine reads one line from stdin without its trailing newline.
func (rt *Runtime) readStdinLine() (string, error) {
	line, err := bufio.NewReader(rt.Stdin).ReadString('\n')
	if err != nil && err != io.EOF {
		return "", apperr.Internal(err)
	}
	return strings.TrimRight(line, "\r\n"), nil
}
