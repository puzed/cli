.PHONY: test gen build

VERSION ?= dev
PLATFORMS ?= linux/amd64 linux/arm64 darwin/amd64 darwin/arm64

test:
	@test -z "$$(gofmt -l cmd internal)" || { gofmt -l cmd internal; echo "run gofmt" >&2; exit 1; }
	go vet ./...
	go test -count=1 ./...
	node tools/gen-client.mjs --check
	sh -n install.sh

gen:
	node tools/gen-client.mjs

# Static, reproducible binaries: the same source, version and Go release give the same bytes.
build:
	mkdir -p dist
	@set -e; for platform in $(PLATFORMS); do \
		os=$${platform%/*}; arch=$${platform#*/}; out=dist/puzed-$$os-$$arch; \
		echo "build $$out"; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch go build -trimpath -buildvcs=false \
			-ldflags='-s -w -buildid= -X github.com/puzed/cli/internal/cli.Version=$(VERSION)' -o $$out ./cmd/puzed; \
	done
	cd dist && { command -v sha256sum >/dev/null && sha256sum puzed-* || shasum -a 256 puzed-*; } > SHA256SUMS
	cat dist/SHA256SUMS
