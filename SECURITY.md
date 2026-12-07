# Security Policy

icloud-cli handles Apple ID passwords, 2FA codes, and long-lived session tokens, so security reports are welcome.

## Reporting a vulnerability

Please **do not open a public issue**. Report privately through
[GitHub Security Advisories](https://github.com/s8a-uk/icloud-cli/security/advisories/new).

Include the affected version (`icloud version`), your OS, and steps to reproduce.
Never include your real Apple ID, password, session files, or cookies in a report.

## Supported versions

Only the latest release receives security fixes.

## Scope

In scope: credential or session handling, file permissions, the localhost sign-in page (`mcp --auth-web`),
the MCP server, and anything that could leak or destroy a user's iCloud data.

Out of scope: problems in Apple's own services. Report those to Apple.
