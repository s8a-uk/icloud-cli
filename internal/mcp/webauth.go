package mcp

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"html/template"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/s8a-uk/icloud-cli/internal/apperr"
	"github.com/s8a-uk/icloud-cli/internal/config"
	"github.com/s8a-uk/icloud-cli/internal/icloud/auth"
	"github.com/s8a-uk/icloud-cli/internal/icloud/cookiejar"
	"github.com/s8a-uk/icloud-cli/internal/session"
	"github.com/s8a-uk/icloud-cli/internal/validate"
)

const defaultWebAuthTTL = 5 * time.Minute

type webAuthStep int

const (
	stepLogin webAuthStep = iota
	step2FA
	stepDone
)

// WebAuthConfig configures a one-time loopback browser sign-in flow.
type WebAuthConfig struct {
	StateDir       string
	DefaultAccount string
	ChinaMainland  bool
	Timeout        time.Duration
	TTL            time.Duration
	Endpoints      *auth.Endpoints
	Now            func() time.Time
}

// WebAuthSession manages an ephemeral 127.0.0.1 HTTP server for Out-of-Band iCloud login.
type WebAuthSession struct {
	cfg       WebAuthConfig
	token     string
	csrfToken string
	url       string
	expiresAt time.Time

	mu        sync.Mutex
	step      webAuthStep
	account   string
	deadline  string
	errMsg    string
	closed    bool
	server    *http.Server
	timer     *time.Timer
	closeOnce sync.Once
}

// StartWebAuth binds an ephemeral 127.0.0.1:0 HTTP server with a cryptographically random URL token.
func StartWebAuth(cfg WebAuthConfig) (*WebAuthSession, error) {
	if cfg.TTL <= 0 {
		cfg.TTL = defaultWebAuthTTL
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = config.DefaultTimeout
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}

	tok, err := randomHex(32)
	if err != nil {
		return nil, apperr.Internal(err)
	}
	csrf, err := randomHex(32)
	if err != nil {
		return nil, apperr.Internal(err)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, apperr.Internal(err)
	}

	s := &WebAuthSession{
		cfg:       cfg,
		token:     tok,
		csrfToken: csrf,
		account:   cfg.DefaultAccount,
		url:       fmt.Sprintf("http://%s/auth/%s", ln.Addr().String(), tok),
		expiresAt: cfg.Now().Add(cfg.TTL).UTC(),
		step:      stepLogin,
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handleRequest)

	s.server = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}
	s.timer = time.AfterFunc(cfg.TTL, func() {
		s.Close()
	})

	go func() {
		_ = s.server.Serve(ln)
	}()

	return s, nil
}

// URL returns the one-time loopback authentication URL.
func (s *WebAuthSession) URL() string { return s.url }

// ExpiresAt returns when this one-time session automatically shuts down.
func (s *WebAuthSession) ExpiresAt() time.Time { return s.expiresAt }

// IsActive reports whether the session is still open and not completed.
func (s *WebAuthSession) IsActive() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.closed && s.step != stepDone && s.cfg.Now().Before(s.expiresAt)
}

// Close shuts down the ephemeral HTTP server immediately.
func (s *WebAuthSession) Close() {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		if s.timer != nil {
			s.timer.Stop()
		}
		s.mu.Unlock()

		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = s.server.Shutdown(ctx)
	})
}

func (s *WebAuthSession) handleRequest(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'")

	prefix := "/auth/" + s.token
	if !strings.HasPrefix(r.URL.Path, prefix) {
		http.NotFound(w, r)
		return
	}
	sub := strings.TrimPrefix(r.URL.Path, prefix)

	switch {
	case sub == "" && r.Method == http.MethodGet:
		s.render(w)
	case sub == "/login" && r.Method == http.MethodPost:
		s.handleLogin(w, r)
	case sub == "/2fa" && r.Method == http.MethodPost:
		s.handle2FA(w, r)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *WebAuthSession) verifyCSRF(r *http.Request) bool {
	got := r.FormValue("csrf")
	return subtle.ConstantTimeCompare([]byte(got), []byte(s.csrfToken)) == 1
}

func (s *WebAuthSession) handleLogin(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	if !s.verifyCSRF(r) {
		http.Error(w, "invalid CSRF token", http.StatusForbidden)
		return
	}

	account := strings.TrimSpace(r.FormValue("account"))
	password := r.FormValue("password")
	force := r.FormValue("force") == "1"

	if err := validate.AppleID(account); err != nil {
		s.setError(account, err.Error())
		s.render(w)
		return
	}
	if password == "" {
		s.setError(account, "Password is required.")
		s.render(w)
		return
	}

	store := session.NewStore(s.cfg.StateDir, account)
	var nextStep webAuthStep
	var deadlineStr string
	var authErr error

	err := store.WithLock(10*time.Second, func() error {
		data, jar, _, err := store.Load()
		if err != nil {
			return err
		}
		data.AccountName = account
		data.ChinaMainland = s.cfg.ChinaMainland

		client := s.newAuthClient(data, jar)
		res, err := client.Login(r.Context(), config.NewSecret(password), auth.LoginOptions{Force: force})
		if err != nil {
			authErr = err
			return nil
		}
		if res.Requires2FA {
			if reqErr := client.Request2FA(r.Context(), "trusted", 0); reqErr != nil {
				authErr = reqErr
				return nil
			}
			if err := store.Save(data, jar); err != nil {
				return err
			}
			nextStep = step2FA
			return nil
		}
		if err := store.Save(data, jar); err != nil {
			return err
		}
		if dl, _, ok := jar.TrustDeadline(); ok {
			deadlineStr = dl.UTC().Format(time.RFC3339)
		}
		nextStep = stepDone
		return nil
	})
	if err != nil {
		s.setError(account, err.Error())
		s.render(w)
		return
	}
	if authErr != nil {
		s.setError(account, authErr.Error())
		s.render(w)
		return
	}

	s.mu.Lock()
	s.account = account
	s.step = nextStep
	s.deadline = deadlineStr
	s.errMsg = ""
	s.mu.Unlock()

	s.render(w)
	if nextStep == stepDone {
		time.AfterFunc(2*time.Second, s.Close)
	}
}

func (s *WebAuthSession) handle2FA(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	if !s.verifyCSRF(r) {
		http.Error(w, "invalid CSRF token", http.StatusForbidden)
		return
	}

	code := strings.TrimSpace(r.FormValue("code"))
	if err := validate.TwoFACode(code); err != nil {
		s.mu.Lock()
		s.errMsg = err.Error()
		s.mu.Unlock()
		s.render(w)
		return
	}

	s.mu.Lock()
	account := s.account
	s.mu.Unlock()

	store := session.NewStore(s.cfg.StateDir, account)
	var deadlineStr string
	var verifyErr error

	err := store.WithLock(10*time.Second, func() error {
		data, jar, existed, err := store.Load()
		if err != nil {
			return err
		}
		if !existed {
			verifyErr = apperr.Auth("not_authenticated", "session expired; please sign in again", 0)
			return nil
		}
		client := s.newAuthClient(data, jar)
		if err := client.Verify2FA(r.Context(), code, "trusted", 0); err != nil {
			verifyErr = err
			return nil
		}
		if err := store.Save(data, jar); err != nil {
			return err
		}
		if dl, _, ok := jar.TrustDeadline(); ok {
			deadlineStr = dl.UTC().Format(time.RFC3339)
		}
		return nil
	})
	if err != nil {
		s.mu.Lock()
		s.errMsg = err.Error()
		s.mu.Unlock()
		s.render(w)
		return
	}
	if verifyErr != nil {
		s.mu.Lock()
		s.errMsg = verifyErr.Error()
		s.mu.Unlock()
		s.render(w)
		return
	}

	s.mu.Lock()
	s.step = stepDone
	s.deadline = deadlineStr
	s.errMsg = ""
	s.mu.Unlock()

	s.render(w)
	time.AfterFunc(2*time.Second, s.Close)
}

func (s *WebAuthSession) newAuthClient(data *session.Data, jar *cookiejar.Jar) *auth.Client {
	eps := auth.DefaultEndpoints(s.cfg.ChinaMainland)
	if s.cfg.Endpoints != nil {
		eps = *s.cfg.Endpoints
	}
	c := auth.NewClient(data, jar, s.cfg.Timeout, eps)
	c.Now = s.cfg.Now
	jar.SetNow(s.cfg.Now)
	return c
}

func (s *WebAuthSession) setError(account, msg string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if account != "" {
		s.account = account
	}
	s.errMsg = msg
}

func (s *WebAuthSession) render(w http.ResponseWriter) {
	s.mu.Lock()
	vm := struct {
		Step       int
		Account    string
		CSRF       string
		BasePath   string
		Error      string
		Deadline   string
		ExpiresMin int
	}{
		Step:       int(s.step),
		Account:    s.account,
		CSRF:       s.csrfToken,
		BasePath:   "/auth/" + s.token,
		Error:      s.errMsg,
		Deadline:   s.deadline,
		ExpiresMin: int(time.Until(s.expiresAt).Minutes()) + 1,
	}
	s.mu.Unlock()

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = webAuthTmpl.Execute(w, vm)
}

func randomHex(nBytes int) (string, error) {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

var webAuthTmpl = template.Must(template.New("webauth").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>icloud-cli (unofficial) — local sign-in</title>
<style>
  :root {
    --bg: #eef1f4;
    --card: #ffffff;
    --text: #1f2933;
    --muted: #5f6b7a;
    --border: #cbd2d9;
    --accent: #0f766e;
    --accent-hover: #115e59;
    --danger-bg: #fff2f2;
    --danger-border: #ffb3b3;
    --danger-text: #b71c1c;
    --ok-bg: #eefaf1;
    --ok-border: #a7e3b7;
    --ok-text: #146c2e;
    --badge-bg: #fdf3d8;
    --badge-text: #8a5a00;
    --shadow: none;
  }
  @media (prefers-color-scheme: dark) {
    :root {
      --bg: #0f1115;
      --card: #1a1d24;
      --text: #f5f5f7;
      --muted: #a1a1aa;
      --border: #2e3340;
      --accent: #2dd4bf;
      --accent-hover: #5eead4;
      --danger-bg: #2c1619;
      --danger-border: #6e2830;
      --danger-text: #ffb4b4;
      --ok-bg: #13291b;
      --ok-border: #235c35;
      --ok-text: #86efac;
      --badge-bg: #3a2e12;
      --badge-text: #f5c76a;
      --shadow: none;
    }
  }
  * { box-sizing: border-box; }
  body {
    margin: 0;
    min-height: 100vh;
    display: grid;
    place-items: center;
    padding: 24px;
    background: var(--bg);
    color: var(--text);
    font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
    line-height: 1.5;
  }
  .card {
    width: 100%;
    max-width: 420px;
    background: var(--card);
    border: 1px solid var(--border);
    border-radius: 6px;
    padding: 28px 24px;
    box-shadow: var(--shadow);
  }
  .badge {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    font-size: 12px;
    font-weight: 600;
    color: var(--badge-text);
    background: var(--badge-bg);
    padding: 4px 10px;
    border-radius: 999px;
    margin-bottom: 16px;
  }
  h1 {
    margin: 0 0 6px;
    font-size: 22px;
    font-weight: 700;
    letter-spacing: -0.02em;
  }
  .sub {
    margin: 0 0 22px;
    font-size: 13.5px;
    color: var(--muted);
  }
  .steps {
    display: flex;
    gap: 8px;
    margin-bottom: 22px;
  }
  .step {
    flex: 1;
    height: 4px;
    border-radius: 999px;
    background: var(--border);
  }
  .step.active { background: var(--accent); }
  .alert {
    padding: 11px 14px;
    border-radius: 10px;
    font-size: 13px;
    margin-bottom: 18px;
    border: 1px solid transparent;
  }
  .alert-error {
    background: var(--danger-bg);
    border-color: var(--danger-border);
    color: var(--danger-text);
  }
  .alert-ok {
    background: var(--ok-bg);
    border-color: var(--ok-border);
    color: var(--ok-text);
  }
  label {
    display: block;
    font-size: 13px;
    font-weight: 600;
    margin-bottom: 6px;
  }
  input[type="email"],
  input[type="text"],
  input[type="password"] {
    width: 100%;
    padding: 11px 13px;
    font-size: 15px;
    color: var(--text);
    background: transparent;
    border: 1px solid var(--border);
    border-radius: 10px;
    margin-bottom: 16px;
    outline: none;
    transition: border-color .15s, box-shadow .15s;
  }
  input:focus {
    border-color: var(--accent);
    box-shadow: 0 0 0 3px color-mix(in srgb, var(--accent) 22%, transparent);
  }
  .code-input {
    font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
    font-size: 24px !important;
    letter-spacing: 0.35em;
    text-align: center;
  }
  .check {
    display: flex;
    align-items: center;
    gap: 8px;
    font-size: 13px;
    color: var(--muted);
    margin: -4px 0 18px;
    cursor: pointer;
  }
  button {
    width: 100%;
    padding: 12px 16px;
    border: 0;
    border-radius: 10px;
    background: var(--accent);
    color: var(--card);
    font-size: 15px;
    font-weight: 600;
    cursor: pointer;
    transition: background .15s;
  }
  button:hover { background: var(--accent-hover); }
  .footer {
    margin-top: 20px;
    padding-top: 14px;
    border-top: 1px solid var(--border);
    font-size: 12px;
    color: var(--muted);
  }
  .kv {
    display: flex;
    justify-content: space-between;
    font-size: 13px;
    padding: 6px 0;
    border-bottom: 1px dashed var(--border);
  }
  .kv:last-child { border-bottom: 0; }
  .kv span:first-child { color: var(--muted); }
  .kv span:last-child { font-weight: 600; font-family: ui-monospace, SFMono-Regular, Menlo, monospace; }
</style>
</head>
<body>
  <main class="card">
    <div class="badge">icloud-cli &middot; unofficial &middot; runs on 127.0.0.1</div>
    <div class="steps">
      <div class="step {{if ge .Step 0}}active{{end}}"></div>
      <div class="step {{if ge .Step 1}}active{{end}}"></div>
      <div class="step {{if ge .Step 2}}active{{end}}"></div>
    </div>

    {{if eq .Step 0}}
      <h1>icloud-cli local sign-in</h1>
      <p class="sub">This page is served by icloud-cli on your own computer. It is not an Apple page and is not affiliated with Apple. Your password is used only for the SRP login to Apple and is never sent to your AI assistant.</p>
      {{if .Error}}<div class="alert alert-error">{{.Error}}</div>{{end}}
      <form method="POST" action="{{.BasePath}}/login" autocomplete="off">
        <input type="hidden" name="csrf" value="{{.CSRF}}">
        <label for="account">Apple ID</label>
        <input id="account" name="account" type="email" value="{{.Account}}" placeholder="you@example.com" required autofocus>
        <label for="password">Password</label>
        <input id="password" name="password" type="password" placeholder="Apple ID password" required>
        <label class="check">
          <input type="checkbox" name="force" value="1">
          <span>Force fresh 2FA (discard saved trust cookie)</span>
        </label>
        <button type="submit">Continue</button>
      </form>
      <div class="footer">One-time session &middot; closes automatically after sign-in or within {{.ExpiresMin}} min.</div>
    {{else if eq .Step 1}}
      <h1>Two-Factor Verification</h1>
      <p class="sub">Enter the 6-digit code sent to your trusted Apple device for <strong>{{.Account}}</strong>.</p>
      {{if .Error}}<div class="alert alert-error">{{.Error}}</div>{{end}}
      <form method="POST" action="{{.BasePath}}/2fa" autocomplete="off">
        <input type="hidden" name="csrf" value="{{.CSRF}}">
        <label for="code">Verification Code</label>
        <input id="code" name="code" class="code-input" type="text" inputmode="numeric" pattern="[0-9]{6}" maxlength="6" placeholder="000000" required autofocus>
        <button type="submit">Verify &amp; Trust Session</button>
      </form>
      <div class="footer">Entering a wrong code will not re-send a new code.</div>
    {{else}}
      <h1>Signed in to iCloud</h1>
      <p class="sub">Your session has been saved to the icloud-cli state directory in your user profile. You can close this tab and return to your MCP client.</p>
      <div class="alert alert-ok">Authentication complete. This local server is shutting down automatically.</div>
      <div class="kv"><span>Account</span><span>{{.Account}}</span></div>
      {{if .Deadline}}<div class="kv"><span>Trust Deadline</span><span>{{.Deadline}}</span></div>{{end}}
    {{end}}
  </main>
</body>
</html>
`))
