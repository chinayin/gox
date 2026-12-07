.DEFAULT_GOAL := help
.PHONY: help test lint lint-fix fmt vet tidy clean coverage install-tools ensure-lint check ci-check

# golangci-lint 版本锁定（随项目走，不依赖全局安装；升级改 .golangci-lint-version 即可）
GOLANGCI_VERSION := $(shell cat .golangci-lint-version)
GOLANGCI := $(CURDIR)/bin/golangci-lint
SUBMODULES := config/provider/nacos config/resolver/alikms

help: ## Show help
	@grep -E '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) | sort | \
		awk 'BEGIN {FS = ":.*?## "}; {printf "  make %-13s - %s\n", $$1, $$2}'

# 内部目标（不带 ## 注释，不出现在 help 列表）
ensure-lint:
	@if [ ! -x "$(GOLANGCI)" ] || ! "$(GOLANGCI)" version 2>/dev/null | grep -q "$(GOLANGCI_VERSION:v%=%)"; then \
		echo "Installing golangci-lint $(GOLANGCI_VERSION) -> ./bin ..."; \
		curl -sSfL https://golangci-lint.run/install.sh | sh -s -- -b ./bin "$(GOLANGCI_VERSION)"; \
	fi

install-tools: ensure-lint ## Install pinned golangci-lint to ./bin
	@echo "golangci-lint $(GOLANGCI_VERSION) ready at $(GOLANGCI)"

test: ## Run tests with race detector
	@echo "Running tests..."
	@go test -v -race -count=1 -timeout 120s ./...
	@for mod in $(SUBMODULES); do \
		echo "Running tests in $$mod..."; \
		(cd $$mod && go test -v -race -count=1 -timeout 120s ./...) || exit 1; \
	done

coverage: ## Generate coverage report
	@echo "Running tests with coverage..."
	@go test -v -race -count=1 -timeout 120s -coverprofile=coverage.txt -covermode=atomic ./...
	@for mod in $(SUBMODULES); do \
		echo "Running tests in $$mod..."; \
		(cd $$mod && go test -v -race -count=1 -timeout 120s ./...) || exit 1; \
	done
	@go tool cover -html=coverage.txt -o coverage.html
	@echo "Coverage report generated: coverage.html"

lint: ensure-lint ## Run linter (pinned version)
	@echo "Running linter ($(GOLANGCI_VERSION))..."
	@$(GOLANGCI) run ./...
	@for mod in $(SUBMODULES); do \
		echo "Running linter in $$mod..."; \
		(cd $$mod && $(GOLANGCI) run ./...) || exit 1; \
	done

lint-fix: ensure-lint ## Run linter with auto-fix
	@echo "Running linter with auto-fix ($(GOLANGCI_VERSION))..."
	@$(GOLANGCI) run --fix ./...
	@for mod in $(SUBMODULES); do \
		echo "Running linter with auto-fix in $$mod..."; \
		(cd $$mod && $(GOLANGCI) run --fix ./...) || exit 1; \
	done

fmt: lint-fix ## Format code (lint + fix)
	@echo "Code formatted successfully!"

vet: ## Run go vet
	@echo "Running go vet..."
	@go vet ./...
	@for mod in $(SUBMODULES); do \
		echo "Running go vet in $$mod..."; \
		(cd $$mod && go vet ./...) || exit 1; \
	done

tidy: ## Tidy go modules (root and submodules)
	@echo "Tidying go modules..."
	@go mod tidy
	@for mod in $(SUBMODULES); do \
		echo "Tidying $$mod..."; \
		(cd $$mod && go mod tidy) || exit 1; \
	done
	@echo "Dependencies tidied!"

clean: ## Clean coverage and test cache
	@echo "Cleaning build artifacts..."
	@rm -f coverage.txt coverage.html
	@go clean -cache -testcache
	@echo "Clean complete!"

check: fmt lint test ## Full local check (run before commit)
	@echo "All checks passed!"

ci-check: lint test ## Run checks for CI (lint + test)
	@echo "All CI checks passed!"
