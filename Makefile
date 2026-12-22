BINARY_NAME := kind-compose-provider
BUILD_DIR := build
VERSION := $(shell git describe --tags --always --dirty 2>/dev/null || echo "dev")
# Where `make install` puts the binary. Set explicitly: under asdf, `go` runs with GOBIN pointing at
# the Go version's own folder, which is not on PATH and disappears on the next Go upgrade.
INSTALL_DIR ?= $(shell go env GOPATH)/bin
LDFLAGS := -ldflags "-X github.com/blairham/kind-compose-provider/command.Version=$(VERSION)"

.PHONY: all build install test e2e fmt vet tidy docs clean check

all: build

build:
	@mkdir -p $(BUILD_DIR)
	go build $(LDFLAGS) -o $(BUILD_DIR)/$(BINARY_NAME) ./cmd/kind-compose-provider

# chaos-lab never looks on PATH: link the result with `chaos-lab dev link`.
install:
	GOBIN=$(INSTALL_DIR) go install $(LDFLAGS) ./cmd/kind-compose-provider
	@echo "installed $(INSTALL_DIR)/$(BINARY_NAME)"

test:
	go test -race ./...

# From nothing back to nothing, twice, on real kind clusters (docker and kind
# required, a few minutes). CHAOS_LAB_ROOT is a chaos-lab checkout after
# `make build examples`; KIND_COMPOSE is a kind-compose with describe.
CHAOS_LAB_ROOT ?= ../chaos-lab
KIND_COMPOSE ?= $(shell command -v kind-compose)
e2e:
	E2E_CHAOS_LAB_ROOT=$(abspath $(CHAOS_LAB_ROOT)) E2E_KIND_COMPOSE=$(abspath $(KIND_COMPOSE)) go test -tags e2e -timeout 45m -count=1 -v $(if $(SCENARIO),-run "^TestNothingToNothing$$/^$(SCENARIO)$$") ./e2e/

fmt:
	go tool gofumpt -w . 2>/dev/null || gofmt -w .

vet:
	go vet ./...

tidy:
	go mod tidy

docs:
	UPDATE_CLI_REFERENCE=1 go test ./command/ -run TestCLIReferenceIsCurrent -count=1

clean:
	rm -rf $(BUILD_DIR)

check: vet test
