package commands

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/s8a-uk/icloud-cli/internal/apperr"
	"github.com/s8a-uk/icloud-cli/internal/cli"
	"github.com/s8a-uk/icloud-cli/internal/output"
	"github.com/s8a-uk/icloud-cli/internal/session"
	"github.com/s8a-uk/icloud-cli/internal/validate"
)

const lockTimeout = 10 * time.Second

func newAuthCommand() *cli.Command {
	return &cli.Command{
		Name:    "auth",
		Summary: "Manage iCloud authentication, 2FA, and trust token renewal",
		Subcommands: []*cli.Command{
			newAuthLoginCommand(),
			newAuth2FACommand(),
			newAuthStatusCommand(),
			newAuthRenewCommand(),
			newAuthLogoutCommand(),
		},
	}
}

func newAuthLoginCommand() *cli.Command {
	return &cli.Command{
		Name:    "login",
		Summary: "Authenticate with Apple ID using SRP-6a",
		Flags: []cli.Flag{
			{Name: "force", Type: cli.FlagBool, Description: "Discard DES... signin trust and trust_token to force fresh 2FA"},
			{Name: "password-file", Type: cli.FlagString, Description: "Path to a private file (0600 on Unix) containing the Apple ID password"},
			{Name: "password-stdin", Type: cli.FlagBool, Description: "Read Apple ID password from stdin"},
			{Name: "send-2fa", Type: cli.FlagBool, Description: "Explicitly request a 2FA code if 2FA is required"},
		},
		Fields: []string{"account", "authenticated", "requires_2fa", "trust_deadline", "trust_token_sha256_prefix"},
		Run: func(ctx context.Context, inv *cli.Invocation) (*output.Result, error) {
			rt := getRuntime(inv)
			paths, cfg, err := rt.resolvePaths(inv)
			if err != nil {
				return nil, err
			}
			account, err := rt.resolveAccount(inv, cfg)
			if err != nil {
				return nil, err
			}
			pw, err := rt.resolvePassword(inv)
			if err != nil {
				return nil, err
			}

			store := session.NewStore(paths.StateDir, account)
			var out map[string]any
			err = store.WithLock(lockTimeout, func() error {
				data, jar, _, err := store.Load()
				if err != nil {
					return err
				}
				data.AccountName = account
				data.ChinaMainland = inv.Bool("china-mainland") || cfg.ChinaMainland

				client, err := rt.newAuthClient(inv, cfg, data, jar)
				if err != nil {
					return err
				}

				res, err := client.Login(ctx, pw, authLoginOpts(inv))
				if err != nil {
					return err
				}

				if res.Requires2FA {
					interactive := rt.IsTTY && !inv.Bool("no-prompt")
					if !interactive {
						if inv.Bool("send-2fa") {
							if reqErr := client.Request2FA(ctx, "trusted", 0); reqErr != nil {
								return reqErr
							}
						}
						if saveErr := store.Save(data, jar); saveErr != nil {
							return saveErr
						}
						return apperr.Auth("two_factor_required", "2FA verification required; complete with 'icloud auth 2fa --code <6digits>'", 409).
							WithHint("run: icloud auth 2fa --code 123456 (or pass --request first if no code arrived)")
					}

					// Interactive TTY login: request 2FA code once (best-effort; Apple may have already pushed it on 409)
					// and prompt for the 6-digit code.
					if reqErr := client.Request2FA(ctx, "trusted", 0); reqErr != nil {
						if rt.Stderr != nil {
							fmt.Fprintf(rt.Stderr, "note: 2FA push request returned (%s); if a code already arrived on your device, enter it below.\n", output.Clean(reqErr.Error(), false))
						}
					} else if rt.Stderr != nil {
						fmt.Fprintln(rt.Stderr, "2FA code requested on your trusted device(s).")
					}
					if saveErr := store.Save(data, jar); saveErr != nil {
						return saveErr
					}
					reader := bufio.NewReader(rt.Stdin)
					const maxAttempts = 3
					var lastErr error
					for attempt := 1; attempt <= maxAttempts; attempt++ {
						if rt.Stderr != nil {
							fmt.Fprint(rt.Stderr, "2FA code (6 digits): ")
						}
						line, rErr := reader.ReadString('\n')
						if rErr != nil && rErr != io.EOF {
							return apperr.Internal(rErr)
						}
						code := strings.TrimSpace(line)
						if vErr := validate.TwoFACode(code); vErr != nil {
							lastErr = vErr
							if rt.Stderr != nil {
								fmt.Fprintf(rt.Stderr, "%s\n", vErr.Error())
							}
							if rErr == io.EOF {
								break
							}
							continue
						}
						if vErr := client.Verify2FA(ctx, code, "trusted", 0); vErr != nil {
							lastErr = vErr
							ae := apperr.As(vErr)
							if ae.Code == "invalid_2fa_code" && attempt < maxAttempts {
								if rt.Stderr != nil {
									fmt.Fprintln(rt.Stderr, "Invalid 2FA code, please try again.")
								}
								continue
							}
							return vErr
						}
						lastErr = nil
						break
					}
					if lastErr != nil {
						return lastErr
					}
				}

				if err := store.Save(data, jar); err != nil {
					return err
				}

				out = map[string]any{
					"account":                   account,
					"authenticated":             true,
					"requires_2fa":              false,
					"trust_token_sha256_prefix": data.TrustTokenPrefix12(),
				}
				if dl, src, ok := jar.TrustDeadline(); ok {
					out["trust_deadline"] = dl.UTC().Format(time.RFC3339)
					out["trust_deadline_source"] = src
				}
				return nil
			})
			if err != nil {
				return nil, err
			}
			return &output.Result{Data: out, Columns: inv.Command.Fields}, nil
		},
	}
}

func newAuth2FACommand() *cli.Command {
	return &cli.Command{
		Name:    "2fa",
		Summary: "Request or verify a 2FA security code",
		Flags: []cli.Flag{
			{Name: "code", Type: cli.FlagString, Description: "6-digit 2FA security code to verify"},
			{Name: "request", Type: cli.FlagBool, Description: "Explicitly request delivery of a 2FA code"},
			{Name: "method", Type: cli.FlagString, Default: "trusted", Enum: []string{"trusted", "sms"}, Description: "2FA delivery/verification method"},
			{Name: "phone-id", Type: cli.FlagString, Default: "1", Description: "Trusted phone number ID for SMS method"},
		},
		Fields: []string{"account", "action", "authenticated", "trust_deadline", "trust_token_sha256_prefix"},
		Run: func(ctx context.Context, inv *cli.Invocation) (*output.Result, error) {
			rt := getRuntime(inv)
			paths, cfg, err := rt.resolvePaths(inv)
			if err != nil {
				return nil, err
			}
			account, err := rt.resolveAccount(inv, cfg)
			if err != nil {
				return nil, err
			}

			code := inv.String("code")
			doReq := inv.Bool("request")
			if !doReq && code == "" {
				return nil, apperr.Usage("missing_2fa_action", "specify --code <6digits> or --request")
			}
			if code != "" {
				if err := validate.TwoFACode(code); err != nil {
					return nil, err
				}
			}
			phoneID, err := strconv.Atoi(inv.String("phone-id"))
			if err != nil || phoneID < 0 {
				return nil, apperr.Usage("invalid_phone_id", "phone-id must be a positive integer")
			}
			method := inv.String("method")

			store := session.NewStore(paths.StateDir, account)
			var out map[string]any
			err = store.WithLock(lockTimeout, func() error {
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

				if doReq && code == "" {
					if err := client.Request2FA(ctx, method, phoneID); err != nil {
						return err
					}
					if err := store.Save(data, jar); err != nil {
						return err
					}
					out = map[string]any{
						"account":       account,
						"action":        "requested",
						"method":        method,
						"authenticated": false,
					}
					return nil
				}

				if err := client.Verify2FA(ctx, code, method, phoneID); err != nil {
					return err
				}
				if err := store.Save(data, jar); err != nil {
					return err
				}
				out = map[string]any{
					"account":                   account,
					"action":                    "verified",
					"authenticated":             true,
					"trust_token_sha256_prefix": data.TrustTokenPrefix12(),
				}
				if dl, src, ok := jar.TrustDeadline(); ok {
					out["trust_deadline"] = dl.UTC().Format(time.RFC3339)
					out["trust_deadline_source"] = src
				}
				return nil
			})
			if err != nil {
				return nil, err
			}
			return &output.Result{Data: out, Columns: inv.Command.Fields}, nil
		},
	}
}

func newAuthStatusCommand() *cli.Command {
	return &cli.Command{
		Name:    "status",
		Summary: "Show saved session state and cookie/trust deadlines",
		Flags: []cli.Flag{
			{Name: "check", Type: cli.FlagBool, Description: "Also validate session online via Apple /validate"},
		},
		Fields: []string{"account", "authenticated", "validated_online", "requires_2fa", "trust_deadline", "trust_deadline_source", "trust_remaining_seconds", "trust_token_sha256_prefix"},
		Run: func(ctx context.Context, inv *cli.Invocation) (*output.Result, error) {
			svc, account, err := getRuntime(inv).resolveService(inv)
			if err != nil {
				return nil, err
			}
			out, err := svc.AuthStatus(ctx, account, inv.Bool("check"))
			if err != nil {
				return nil, err
			}
			return &output.Result{Data: out, Columns: inv.Command.Fields}, nil
		},
	}
}

func newAuthRenewCommand() *cli.Command {
	return &cli.Command{
		Name:    "renew",
		Summary: "Validate session and renew DES/HSA trust tokens before expiration",
		Flags: []cli.Flag{
			{Name: "within", Type: cli.FlagString, Default: "14d", Description: "Renew trust session when trust_deadline is within this duration"},
			{Name: "force", Type: cli.FlagBool, Description: "Call /2sv/trust even if trust_deadline is not yet within threshold"},
			{Name: "validate-only", Type: cli.FlagBool, Description: "Only call /validate without calling /2sv/trust"},
			{Name: "password-file", Type: cli.FlagString, Description: "Optional private password file (0600 on Unix) to refresh expired idmsa scnt before /2sv/trust"},
		},
		Fields: []string{"account", "action", "before_trust_deadline", "after_trust_deadline", "trust_deadline_source", "trust_token_changed", "trust_token_sha256_prefix"},
		Run: func(ctx context.Context, inv *cli.Invocation) (*output.Result, error) {
			rt := getRuntime(inv)
			paths, cfg, err := rt.resolvePaths(inv)
			if err != nil {
				return nil, err
			}
			account, err := rt.resolveAccount(inv, cfg)
			if err != nil {
				return nil, err
			}
			within, err := validate.Duration(inv.String("within"))
			if err != nil {
				return nil, err
			}

			store := session.NewStore(paths.StateDir, account)
			var res any
			err = store.WithLock(lockTimeout, func() error {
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

				renewOpts := authRenewOpts(within, inv)
				renewRes, err := client.Renew(ctx, renewOpts)
				if err != nil {
					ae := apperr.As(err)
					if ae.Code == "trust_session_rejected" {
						// idmsa scnt/session_id expires after ~15m. Refresh via trusted SRP (no 2FA)
						// if a password is available, then retry /2sv/trust.
						pw, hasPw, pwErr := optionalPasswordForReauth(rt, inv, "Apple ID password (for session renewal): ")
						if pwErr != nil {
							return pwErr
						}
						if !hasPw {
							return ae.WithHint("idmsa scnt expired; pass --password-file (or ICLOUD_PASSWORD_FILE) to refresh without 2FA, or run: icloud auth login --force")
						}
						loginRes, loginErr := client.Login(ctx, pw, authLoginNoForce())
						if loginErr != nil {
							return loginErr
						}
						if loginRes.Requires2FA {
							return apperr.Auth("two_factor_required", "renewal requires 2FA; run 'icloud auth login --force'", 409)
						}
						renewRes, err = client.Renew(ctx, renewOpts)
					}
				}
				// trust_not_extended still refreshed the session (HSA-TRUST, tokens), so keep it.
				if err != nil && apperr.As(err).Code != "trust_not_extended" {
					return err
				}
				if saveErr := store.Save(data, jar); saveErr != nil {
					return saveErr
				}
				if err != nil {
					return err
				}
				res = renewRes
				return nil
			})
			if err != nil {
				return nil, err
			}
			return &output.Result{Data: res, Columns: inv.Command.Fields}, nil
		},
	}
}

func newAuthLogoutCommand() *cli.Command {
	return &cli.Command{
		Name:    "logout",
		Summary: "Remove saved session and cookies",
		Flags: []cli.Flag{
			{Name: "keep-trust", Type: cli.FlagBool, Description: "Keep DES... and HSA-TRUST cookies while clearing the active session"},
		},
		Fields: []string{"account", "cleared", "kept_trust"},
		Run: func(ctx context.Context, inv *cli.Invocation) (*output.Result, error) {
			rt := getRuntime(inv)
			paths, cfg, err := rt.resolvePaths(inv)
			if err != nil {
				return nil, err
			}
			account, err := rt.resolveAccount(inv, cfg)
			if err != nil {
				return nil, err
			}

			keepTrust := inv.Bool("keep-trust")
			store := session.NewStore(paths.StateDir, account)
			err = store.WithLock(lockTimeout, func() error {
				return store.Clear(keepTrust)
			})
			if err != nil {
				return nil, err
			}
			return &output.Result{
				Data: map[string]any{
					"account":    account,
					"cleared":    true,
					"kept_trust": keepTrust,
				},
				Columns: inv.Command.Fields,
			}, nil
		},
	}
}
