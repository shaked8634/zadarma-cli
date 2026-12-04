.PHONY: fmt fmt-check lint lint-fix test gosec govulncheck build ci hooks-install

GO ?= go
# Keep the compiler/export format compatible with the pinned analyzers.
export GOTOOLCHAIN := go1.26.11
GOLANGCI_LINT ?= $(HOME)/.local/bin/golangci-lint-v2.10.1
GOSEC ?= $(HOME)/.local/bin/gosec-v2.30.0
GOVULNCHECK := $(GO) run -ldflags='-s -w' golang.org/x/vuln/cmd/govulncheck@v1.8.0

fmt:
	git ls-files -z -- '*.go' | xargs -0 -r gofmt -w

fmt-check:
	git ls-files -z -- '*.go' | xargs -0 -r gofmt -l | awk '{ print } END { exit (NR > 0) }'

lint:
	$(GOLANGCI_LINT) run --timeout 5m

lint-fix:
	$(GOLANGCI_LINT) run --fix --timeout 5m

test:
	$(GO) test ./...

gosec: gosec-install
	"$(GOSEC)" -quiet ./...

# Report existing findings in CI until they are triaged; make gosec is strict.
.PHONY: gosec-report
gosec-report: gosec-install
	"$(GOSEC)" -no-fail -quiet ./...

govulncheck:
	$(GOVULNCHECK) ./...

build:
	$(GO) build ./...

ci: fmt-check lint test gosec-report govulncheck build

.PHONY: lint-install gosec-install
lint-install:
	sh scripts/install-ci-linter.sh golangci-lint "$(GOLANGCI_LINT)"

gosec-install:
	sh scripts/install-ci-linter.sh gosec "$(GOSEC)"

hooks-install: lint-install
	pre-commit install --install-hooks
