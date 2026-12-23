# icloud-cli

A **zero-dependency** command-line client for Apple iCloud, written with the Go standard library only.
Designed for humans, unattended scripts (cron / systemd timers), and AI agents.

[日本語版 README はこちら](README.ja.md)

> [!IMPORTANT]
> **Unofficial project.** icloud-cli is not affiliated with, endorsed by, or supported by Apple Inc.
> It talks to the same undocumented web APIs that icloud.com uses. Apple can change them at any time,
> so commands may break without notice, and unusual sign-in activity may trigger extra verification
> or a temporary account lock. Use it at your own risk.
> iCloud, Apple ID, and Find My are trademarks of Apple Inc.

## Features

- **Zero external dependencies**: Pure Go standard library (`go.mod` has no `require`, no `go.sum`, enforced by `make deps-check`), including Apple SRP-6a (`NG_2048`, SHA-256, `s2k` / `s2k_fo`) via `crypto/pbkdf2` and `math/big`.
- **Proactive trust token renewal (`icloud auth renew`)**:
  - Tracks both the 30-day `DES…` signin-trust cookie (`idmsa.apple.com`) and the 90-day `X-APPLE-WEBAUTH-HSA-TRUST` cookie (`icloud.com`).
  - Renews via `/2sv/trust` + `/accountLogin` automatically when `min(DES, HSA-TRUST)` falls within `--within` (default `14d`).
  - Apple often extends only HSA-TRUST. If the deadline does not move, or `DES…` is gone, `renew` exits with `4` (`trust_not_extended` / `signin_trust_missing`): run `icloud auth login --force` (2FA).
  - Never auto-sends 2FA codes in non-interactive runs, never wipes cached sessions on Apple 5xx / network errors, and detects early revocation (`session_revoked_before_expiry`).
- **Careful credential & session storage**:
  - Session and cookie files (`$XDG_STATE_HOME/icloud-cli/`) are plain JSON that contain long-lived trust tokens: treat them like a password.
  - On Linux/macOS they are created `0600` in a `0700` directory, and password files with looser permissions are refused. On Windows, the files inherit your user profile's ACL (no extra permission check).
  - Exclusive file locking (`flock` / `LockFileEx`) and atomic `temp -> fsync -> rename` writes.
  - Passwords are never saved to disk by the CLI.
- **Services**:
  - `auth` (`login`, `2fa`, `status`, `renew`, `logout`)
  - `devices` (Find My: `list`, `get`, `locate`, `play-sound`, `display-message`, `lost-mode`)
  - `account` (`devices`, `storage`, `plan`, `family`)
  - `drive` (`ls`, `get`, `upload`, `mkdir`, `rename`, `mv`, `trash`, `trash-ls`, `recover`, `delete-forever`)
  - `calendar` (`list`, `add-calendar`, `remove-calendar`, `events`, `get-event`, `add-event`, `delete-event`)
  - `contacts` (`list`, `search`, `me`)
  - `reminders` (`lists`, `list`, `add`, `complete`, `delete` via CloudKit)
  - `notes` (`folders`, `list`, `get` with gzip+protobuf body decoding via CloudKit)
  - `photos` (`count`, `albums`, `list` with smart-album/album/pagination & CPLAsset metadata, `download` via CloudKit)
  - `hidemyemail` (`list`, `generate`, `deactivate`, `reactivate`, `delete`)
  - `invites` (`list` via CloudKit)
  - `mail` (`folders`, `list`, `get`; read-only, requires an @icloud.com address. `get` does not mark messages as read)
  - `mcp` (stdio MCP server for Claude Desktop and other MCP clients; read-only unless `--allow-write`, with optional `--auth-web` localhost browser sign-in)
  - `config`, `doctor`, `schema`, `completion`, `version`
- **Machine-friendly output contract**:
  - `stdout` emits data only (`json` off a TTY, `table` on a TTY, plus `ndjson` and `--fields`).
  - `stderr` emits structured JSON errors (`{"error":{"code","message","http_status","retryable",...}}`) and clear exit codes (`0` ok, `1` internal error, `2` usage, `3` not found, `4` auth/2FA, `5` rejected, `6` rate limited, `7` network, `8` server error, `9` integrity/permissions, `130` interrupted).

## Installation

- **Prebuilt binaries**: download an archive for Linux (x64/arm64), macOS (Intel/Apple silicon), or Windows (x64/arm64) from [Releases](https://github.com/s8a-uk/icloud-cli/releases) and check it against `SHA256SUMS`.
- **Claude Desktop extension (macOS/Windows)**: see [MCP server](#mcp-server).
- **With Go** (the version in `go.mod`): `go install github.com/s8a-uk/icloud-cli/cmd/icloud@latest`
- **From source**: `make build` builds `bin/icloud` inside the dev container (Docker and make required).

## Quick Start

```bash
# Interactive login (SRP-6a)
./bin/icloud auth login --account you@example.com

# If 2FA is required:
./bin/icloud auth 2fa --account you@example.com --code 123456

# Inspect cookie and trust deadlines (offline)
./bin/icloud auth status --account you@example.com

# Unattended periodic renewal (e.g. hourly/daily cron or systemd timer)
./bin/icloud auth renew --account you@example.com --within 14d

# Force a fresh login (discards DES… and trust_token, then goes through 2FA again)
./bin/icloud auth login --force --account you@example.com

# Query iCloud services
./bin/icloud devices list --account you@example.com
./bin/icloud account storage --account you@example.com
./bin/icloud drive ls --account you@example.com
```

## Passwords and environment variables

The password is resolved in this order: `--password-file`, `ICLOUD_PASSWORD_FILE`, `--password-stdin`, `ICLOUD_PASSWORD`, then an interactive prompt.

| Variable | Purpose |
| --- | --- |
| `ICLOUD_ACCOUNT` | Default Apple ID (overridden by `--account`) |
| `ICLOUD_PASSWORD_FILE` | Path to a password file (must be `0600` on Linux/macOS) |
| `ICLOUD_PASSWORD` | Plain-text password. Discouraged: environment variables can leak through process listings, crash reports, and CI logs. Prefer a password file or `--password-stdin`. |
| `XDG_CONFIG_HOME` / `XDG_STATE_HOME` | Base directories for `config.json` and session files |

Non-secret defaults live in `config.json`: see `icloud config show` and `icloud config set --default-account you@example.com --timeout-seconds 60`.

## MCP server

`icloud mcp` serves iCloud tools over stdio. It exposes **read-only tools by default**. Tools that change data
(Drive, Calendar, Reminders, Find My sound) are available only when you start it with `--allow-write`.

Tool results can contain text written by other people (shared notes, calendar invitations). An AI client
may follow instructions hidden in that text, so enable `--allow-write` only with a client that asks you
before each tool call.

### Claude Desktop extension (macOS / Windows)

1. From [Releases](https://github.com/s8a-uk/icloud-cli/releases), download the `icloud-mcp_<version>_<os>_<arch>.mcpb` that matches your computer: `darwin_arm64` (Apple silicon Mac), `darwin_amd64` (Intel Mac), `windows_amd64` (most Windows PCs), or `windows_arm64` (Windows on Arm).
2. Open the file (or drag it into Claude Desktop's Settings → Extensions) and enter your Apple ID.
3. Ask Claude to sign in to iCloud. It replies with a link to a one-time page. Check that the link starts with `http://127.0.0.1:`, open it, and enter your password and 2FA code there; they never pass through the chat.

The extension is read-only. To enable write tools, configure the server manually with `--allow-write` as below.

### Manual configuration

`claude_desktop_config.json` (other MCP clients use the same `command` and `args`):

```json
{
  "mcpServers": {
    "icloud": {
      "command": "/path/to/icloud",
      "args": ["mcp", "--account", "you@example.com", "--auth-web"]
    }
  }
}
```

On Windows, give the absolute path to `icloud.exe` and double each backslash, for example
`"command": "C:\\Users\\you\\bin\\icloud.exe"`. Do not rely on relative paths: Claude Desktop may start
servers in a fixed working directory such as `C:\Windows\System32`.

Run `icloud auth login` first, or keep `--auth-web` to sign in from a one-time page on `127.0.0.1`.

## Development

All build, lint, test, and dependency checks run inside the dev container:

```bash
make check   # gofmt check, go vet, staticcheck, go test -race, deps-check
make smoke   # build bin/icloud and run version/schema smoke checks
make dist    # release archives, .mcpb bundles (macOS/Windows) and SHA256SUMS for linux, darwin, windows (amd64/arm64)
```

## Limitations

- Accounts with **Advanced Data Protection (ADP)** or mandatory **FIDO security keys** are not supported (Apple web API limitation).
- `--timeout` (default `30s`) bounds each API call. For `drive get`, `drive upload`, and `photos download` it only bounds the wait for the server's response, so large files are not cut off. Press Ctrl-C to stop a stalled transfer.

## Security

See [SECURITY.md](SECURITY.md) for how to report a vulnerability.

## Acknowledgements

The protocol knowledge behind this tool (endpoints, request shapes, and the SRP sign-in flow) comes from
[pyicloud](https://github.com/timlaing/pyicloud) (MIT License). icloud-cli is an independent Go
implementation written for feature parity with it.

## License

[MIT](LICENSE)
