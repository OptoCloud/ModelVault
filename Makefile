# Build: the SvelteKit UI first (it is embedded), then one static Go binary.
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
OUT ?= dist/modelvault-linux-amd64

.PHONY: all web build test clean
all: test build

web:
	cd web && pnpm install --frozen-lockfile && pnpm run build

build: web
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "-s -w -X main.version=$(VERSION)" -o $(OUT) .

test:
	go vet ./...
	go test ./...

clean:
	rm -rf dist web/build/* web/.svelte-kit
