#!/bin/sh
set -eu

if [ -f go.sum ]; then
    echo "error: go.sum must not exist (zero external dependencies required)" >&2
    exit 1
fi

if grep -Eq '^[[:space:]]*require\b' go.mod; then
    echo "error: go.mod must not contain any require directives" >&2
    exit 1
fi

bad=$(go list -deps -f '{{if not .Standard}}{{.ImportPath}}{{end}}' ./... | sort -u | grep -v '^github\.com/s8a-uk/icloud-cli\(/.*\)\?$' || true)
if [ -n "$bad" ]; then
    echo "error: non-stdlib dependencies detected:" >&2
    printf '%s\n' "$bad" >&2
    exit 1
fi

echo "deps-check: ok (zero external dependencies)"
