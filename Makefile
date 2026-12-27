SHELL := /bin/bash
.DEFAULT_GOAL := help

MODULE := github.com/homepage408/golang-microservices

# Use exactly the toolchain pinned in go.mod, also for tools started with
# "go run pkg@version", which would otherwise pick their own Go version.
export GOTOOLCHAIN := $(shell awk '$$1 == "toolchain" {print $$2}' go.mod)

# Tool versions are pinned here only.
GOLANGCI_LINT := go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.16.0
GOVULNCHECK   := go run golang.org/x/vuln/cmd/govulncheck@v1.11.0

VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT  ?= $(shell git rev-parse HEAD 2>/dev/null)
LDFLAGS := -X $(MODULE)/pkg/buildinfo.version=$(VERSION) -X $(MODULE)/pkg/buildinfo.commit=$(COMMIT)

.PHONY: help
help: ## Show this help
	@grep -hE '^[a-zA-Z_-]+:.*## ' $(MAKEFILE_LIST) | awk -F ':.*## ' '{printf "  %-18s %s\n", $$1, $$2}'

.PHONY: build
build: ## Compile all packages
	go build -ldflags "$(LDFLAGS)" ./...

.PHONY: test
test: ## Run unit tests with the race detector
	go test -race ./...

.PHONY: test-integration
test-integration: ## Run integration tests, needs Docker
	go test -race -tags integration ./test/integration/...

.PHONY: lint
lint: ## Check formatting, code quality and dependency rules
	$(GOLANGCI_LINT) run ./...

.PHONY: fmt
fmt: ## Format the code
	$(GOLANGCI_LINT) fmt ./...

.PHONY: vuln
vuln: ## Check dependencies for known vulnerabilities
	$(GOVULNCHECK) ./...

.PHONY: tidy
tidy: ## Tidy go.mod and go.sum
	go mod tidy

.PHONY: tidy-check
tidy-check: ## Fail when go.mod or go.sum is not tidy
	go mod tidy -diff

# --- Local environment --------------------------------------------------------

.PHONY: env
env: ## Create .env with random local passwords
	@scripts/gen-env.sh

.PHONY: up
up: env ## Start local dependencies and create Kafka topics
	docker compose up -d --wait
	@set -a && . ./.env && set +a && go run ./tools/topics

.PHONY: db-setup
db-setup: env ## Create the databases and roles on an existing PostgreSQL server
	@scripts/setup-db.sh

.PHONY: down
down: ## Stop local dependencies, keep their data
	docker compose down

.PHONY: reset
reset: ## Stop local dependencies and DELETE their data
	@read -r -p "Delete all local data of this project? Type yes: " answer && [ "$$answer" = yes ]
	docker compose down --volumes

# --- Migrations: make migrate-up [SERVICE=auth] --------------------------------

SERVICES := $(patsubst services/%-service/migrations,%,$(wildcard services/*-service/migrations))

.PHONY: migrate-up
migrate-up: ## Apply migrations of all services, or of SERVICE
	@set -e; for s in $(or $(SERVICE),$(SERVICES)); do \
		scripts/with-env.sh $$s migrator go run ./tools/migrate services/$$s-service/migrations up; done

.PHONY: migrate-down
migrate-down: ## Revert the latest migration of SERVICE
	@test -n "$(SERVICE)" || { echo "SERVICE is required, for example SERVICE=auth" >&2; exit 1; }
	@scripts/with-env.sh $(SERVICE) migrator go run ./tools/migrate services/$(SERVICE)-service/migrations down

.PHONY: migrate-new
migrate-new: ## Create empty migration files, needs SERVICE and NAME
	@scripts/new-migration.sh "$(SERVICE)" "$(NAME)"

# --- Services -----------------------------------------------------------------

.PHONY: run-auth run-user
run-auth run-user: run-%: ## Run a service on the host, for example run-auth
	@mkdir -p bin && go build -ldflags "$(LDFLAGS)" -o bin/$*-service ./services/$*-service/cmd
	@exec scripts/with-env.sh $* app bin/$*-service
