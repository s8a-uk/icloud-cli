# All targets except dist-local run inside the dev container. Nothing is built or installed on the host.
SHELL := /bin/sh
export HOST_UID := $(shell id -u)
export HOST_GID := $(shell id -g)

COMPOSE := docker compose
EXEC    := $(COMPOSE) exec -T dev
PKG     := github.com/s8a-uk/icloud-cli
# Without the leading "v": v0.1.0 -> 0.1.0, the same as a release build.
VERSION ?= $(patsubst v%,%,$(shell git describe --tags --always --dirty 2>/dev/null || echo dev))
# Archive timestamps come from the last commit, so the same commit gives the same archives.
SOURCE_DATE_EPOCH ?= $(shell git log -1 --format=%ct 2>/dev/null || echo 0)
LDFLAGS := -s -w -X $(PKG)/internal/buildinfo.Version=$(VERSION)
GOBUILD := go build -trimpath -buildvcs=false -ldflags "$(LDFLAGS)"
ARGS    ?=

.PHONY: up down rebuild sh build run test fmt fmt-check vet lint deps-check check \
        dist dist-local smoke clean

up:
	@$(COMPOSE) up -d --build --quiet-build --quiet-pull dev

down:
	$(COMPOSE) down

rebuild:
	$(COMPOSE) build --no-cache dev
	$(COMPOSE) up -d dev

sh: up
	$(COMPOSE) exec dev bash

build: up
	$(EXEC) $(GOBUILD) -o bin/icloud ./cmd/icloud

run: up
	$(EXEC) go run ./cmd/icloud $(ARGS)

test: up
	$(EXEC) env CGO_ENABLED=1 go test -race ./... $(ARGS)

fmt: up
	$(EXEC) gofmt -w .

fmt-check: up
	@$(EXEC) sh -c 'out=$$(gofmt -l .); if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi'

vet: up
	$(EXEC) go vet ./...

lint: vet
	$(EXEC) staticcheck ./...

deps-check: up
	$(EXEC) sh scripts/deps-check.sh

check: fmt-check lint test deps-check

# Release archives (tar.gz, zip for Windows), MCP Bundles (.mcpb, for Claude Desktop on macOS/Windows;
# "mcp" in the file name is what the MCP Registry requires) and SHA256SUMS in dist/, built in the dev container.
dist: up
	$(EXEC) make dist-local VERSION=$(VERSION) SOURCE_DATE_EPOCH=$(SOURCE_DATE_EPOCH)

# The one target that runs wherever Go is installed: the dev container, or the release job.
# dist/ is emptied, not removed, so only dist/ itself needs to be writable.
dist-local:
	set -e; mkdir -p dist; find dist -mindepth 1 -delete; \
	for t in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64; do \
	  os=$${t%/*}; arch=$${t#*/}; d=icloud_$(VERSION)_$${os}_$${arch}; exe=; \
	  if [ $$os = windows ]; then exe=.exe; fi; \
	  mkdir -p dist/$$d; \
	  CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch $(GOBUILD) -o dist/$$d/icloud$$exe ./cmd/icloud; \
	  cp LICENSE README.md README.ja.md dist/$$d/; \
	  find dist/$$d -exec touch -d @$(SOURCE_DATE_EPOCH) {} +; \
	  if [ $$os = windows ]; then \
	    (cd dist && zip -qrX $$d.zip $$d); \
	  else \
	    tar -C dist --sort=name --owner=0 --group=0 --numeric-owner --mode='a=rX,u+w' \
	      --mtime=@$(SOURCE_DATE_EPOCH) -cf - $$d | gzip -n > dist/$$d.tar.gz; \
	  fi; \
	  if [ $$os != linux ]; then \
	    p=$$os; if [ $$os = windows ]; then p=win32; fi; \
	    m=dist/mcpb_$${os}_$${arch}; mkdir -p $$m/server; \
	    cp dist/$$d/icloud$$exe $$m/server/; chmod 755 $$m/server/icloud$$exe; cp LICENSE $$m/; \
	    sed -e 's/@VERSION@/$(VERSION)/' -e "s/@BIN@/icloud$$exe/g" -e "s/@PLATFORM@/$$p/" \
	      packaging/mcpb/manifest.json.in > $$m/manifest.json; \
	    find $$m -exec touch -d @$(SOURCE_DATE_EPOCH) {} +; \
	    (cd $$m && zip -qrX ../icloud-mcp_$(VERSION)_$${os}_$${arch}.mcpb manifest.json LICENSE server); \
	    find $$m -delete; \
	  fi; \
	  find dist/$$d -delete; \
	done; cd dist && sha256sum *.tar.gz *.zip *.mcpb > SHA256SUMS

smoke: build
	$(EXEC) ./bin/icloud version
	$(EXEC) ./bin/icloud schema

clean:
	rm -rf bin dist
