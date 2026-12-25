BINARY      := soroprobe
PKG         := github.com/soroworks/soroprobe
VERSION     ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo devel)
LDFLAGS     := -X main.version=$(VERSION)
GO          ?= go

# Pinned so `make lint` runs exactly the version CI runs. Override
# GOLANGCI_LINT to use an already-installed binary instead.
GOLANGCI_LINT_VERSION ?= v2.13.2
GOLANGCI_LINT         ?= go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)

# The Stellar SDK requires Go 1.25. GOTOOLCHAIN=auto lets an older local `go`
# fetch the right toolchain automatically rather than failing to build.
export GOTOOLCHAIN ?= auto

.PHONY: all
all: tidy fmt vet test build

.PHONY: build
build: ## Build the soroprobe binary into ./bin
	$(GO) build -ldflags "$(LDFLAGS)" -o bin/$(BINARY) ./cmd/soroprobe

.PHONY: install
install: ## Install soroprobe into GOBIN
	$(GO) install -ldflags "$(LDFLAGS)" ./cmd/soroprobe

## Run the full test suite after making changes and before submitting them.
.PHONY: test
test: ## Run the test suite (never touches the network)
	$(GO) test ./...

## Check for data races when changing concurrent code or validating a release.
.PHONY: test-race
test-race: ## Run the test suite with the race detector
	$(GO) test -race ./...

## Measure test coverage when assessing how thoroughly the suite exercises code.
.PHONY: cover
cover: ## Run tests and open a coverage report
	$(GO) test -coverprofile=coverage.out ./...
	$(GO) tool cover -func=coverage.out | tail -1

## Format Go source after editing it and before committing changes.
.PHONY: fmt
fmt: ## Format all Go source
	$(GO) fmt ./...

## Run Go's static analysis after making changes and before submitting them.
.PHONY: vet
vet: ## Run go vet
	$(GO) vet ./...

## Run golangci-lint after making changes and before submitting or merging them.
.PHONY: lint
lint: ## Run golangci-lint (pinned to the version CI uses)
	$(GOLANGCI_LINT) run --timeout=5m ./...

## Synchronize go.mod and go.sum after dependency changes and before committing.
.PHONY: tidy
tidy: ## Tidy go.mod and go.sum
	$(GO) mod tidy

## Run the standard pre-submit validation and regenerate man pages before submitting changes.
.PHONY: check
check: fmt vet test man ## Format, vet, test, and regenerate man pages

## Re-record test fixtures from the live testnet after a protocol upgrade or when a test needs new network data.
.PHONY: fixtures
fixtures: ## Re-record test fixtures from the live testnet
	$(GO) run ./internal/stellar/stellartest/record $(FIXTURE_FLAGS)

## Generate man pages from the CLI help text after changing the CLI and before a release.
.PHONY: man
man: ## Generate man pages from the CLI help text
	$(GO) run ./cmd/soroprobe/gen-man

.PHONY: run
run: ## Run the HTTP API locally
	$(GO) run ./cmd/soroprobe serve

.PHONY: docker
docker: ## Build the Docker image
	docker build -t $(BINARY):$(VERSION) -t $(BINARY):latest .

.PHONY: clean
clean: ## Remove build artifacts
	rm -rf bin coverage.out

.PHONY: help
help: ## Show this help
	@grep -hE '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) \
		| awk 'BEGIN {FS = ":.*?## "}; {printf "  \033[36m%-12s\033[0m %s\n", $$1, $$2}'
