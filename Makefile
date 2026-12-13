GOLANGCI_LINT_VERSION := v2.15.0
GOLANGCI_LINT_HOST := $(shell go env GOHOSTOS)-$(shell go env GOHOSTARCH)
GOLANGCI_LINT_DIR := $(CURDIR)/.tools/golangci-lint/$(GOLANGCI_LINT_VERSION)/$(GOLANGCI_LINT_HOST)
GOLANGCI_LINT := $(GOLANGCI_LINT_DIR)/golangci-lint

.PHONY: build test lint snapshot tag

build:
	@ go build -o restreamer -ldflags="-s -w" cmd/restreamer/main.go

test:
	@ go test ./...

lint: $(GOLANGCI_LINT)
	@ "$(GOLANGCI_LINT)" run --fix

$(GOLANGCI_LINT):
	@ mkdir -p "$(GOLANGCI_LINT_DIR)"
	@ set -e; installer=$$(mktemp); trap 'rm -f "$$installer"' EXIT; \
		curl -fsSL "https://raw.githubusercontent.com/golangci/golangci-lint/$(GOLANGCI_LINT_VERSION)/install.sh" -o "$$installer"; \
		sh "$$installer" -b "$(GOLANGCI_LINT_DIR)" "$(GOLANGCI_LINT_VERSION)"

snapshot:
	@ goreleaser release --snapshot --clean

tag:
	@ git tag -f -a ${TAG} -m ${TAG}
	@ git push -f origin ${TAG}
