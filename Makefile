GOLANGCI_LINT_VERSION ?= v2.16.0
# A stale GOROOT in a shell profile breaks Go.
GO := env -u GOROOT go

.PHONY: build test lint generate secrets
build: ## Build ./berth
	$(GO) build -o berth ./cmd/berth

test:
	$(GO) test ./...

lint:
	$(GO) run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION) run ./...

generate:
	$(GO) generate ./...

secrets: ## Look for secrets in the history
	docker run --rm -v "$(CURDIR):/repo:ro" ghcr.io/gitleaks/gitleaks:v8.30.1 git /repo --redact --no-banner
