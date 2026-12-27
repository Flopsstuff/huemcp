# Builds the Go service. The version comes from ../package.json, so the
# repository keeps one version for both builds.
VERSION := $(shell sed -n 's/^  "version": *"\([^"]*\)".*/\1/p' ../package.json)
LDFLAGS := -s -w -X main.version=$(VERSION)
GOFLAGS := -trimpath
OUT     := bin

export CGO_ENABLED := 0

.PHONY: build release test vet clean

# The binary for this machine.
build:
	go build $(GOFLAGS) -ldflags "$(LDFLAGS)" -o $(OUT)/huemcp ./cmd/huemcp

# Static binaries for the release.
release:
	GOOS=linux  GOARCH=arm GOARM=6 go build $(GOFLAGS) -ldflags "$(LDFLAGS)" -o $(OUT)/huemcp-linux-armv6 ./cmd/huemcp
	GOOS=linux  GOARCH=arm64       go build $(GOFLAGS) -ldflags "$(LDFLAGS)" -o $(OUT)/huemcp-linux-arm64 ./cmd/huemcp
	GOOS=linux  GOARCH=amd64       go build $(GOFLAGS) -ldflags "$(LDFLAGS)" -o $(OUT)/huemcp-linux-amd64 ./cmd/huemcp
	GOOS=darwin GOARCH=arm64       go build $(GOFLAGS) -ldflags "$(LDFLAGS)" -o $(OUT)/huemcp-darwin-arm64 ./cmd/huemcp

vet:
	go vet ./...

test:
	go test ./...

clean:
	rm -rf $(OUT)
