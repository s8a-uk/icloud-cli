# Contributing

Thanks for your interest in icloud-cli.

## Ground rules

- **Zero external dependencies.** Use the Go standard library only. `go.mod` has no `require` and there is no `go.sum`; `make deps-check` enforces this.
- **Build and test inside the dev container.** Every `make` target runs in Docker, so nothing is installed on your machine.
- **No real account data.** Tests use `httptest` mocks and fake values such as `alice@example.com`. Never commit real Apple IDs, session files, cookies, or personal data.
- **Destructive commands need a confirmation.** A CLI command that deletes or irreversibly changes data requires `--yes`, and an MCP tool that writes data is exposed only with `mcp --allow-write`.

## Workflow

```bash
make check   # gofmt check, go vet, staticcheck, go test -race, deps-check
make smoke   # build bin/icloud and run version/schema smoke checks
```

Open a pull request against `main` once `make check` passes. For security issues, follow [SECURITY.md](SECURITY.md) instead.
