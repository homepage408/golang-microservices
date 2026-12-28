SHELL := /bin/bash
.DEFAULT_GOAL := help

MODULE := github.com/homepage408/golang-microservices

# Use exactly the toolchain pinned in go.mod, also for tools started with
# "go run pkg@version", which would otherwise pick their own Go version.
export GOTOOLCHAIN := $(shell awk '$$1 == "toolchain" {print $$2}' go.mod)

# Tool versions are pinned here only.
GOLANGCI_LINT := go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.16.0
GOVULNCHECK   := go run golang.org/x/vuln/cmd/govulncheck@v1.11.0
# The Go plugins are pinned in buf.gen.yaml.
BUF           := go run github.com/bufbuild/buf/cmd/buf@v1.76.0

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
# Without -count=1, Go would reuse old E2E results: it does not see that the test
# builds the services.
test-integration: ## Run integration and E2E tests, needs Docker
	go test -race -count=1 -tags integration ./test/... ./services/... ./pkg/...

.PHONY: load
load: ## Measure how fast one popular ticket type sells, needs Docker
	go test -count=1 -v -tags load ./test/load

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

# --- Protobuf -----------------------------------------------------------------

.PHONY: proto
proto: ## Lint the proto files and generate Go code into gen/
	$(BUF) lint
	$(BUF) generate

.PHONY: proto-check
proto-check: proto ## Fail when gen/ is outdated
	@test -z "$$(git status --porcelain -- gen)" || { git status --short -- gen; echo 'gen/ is outdated, run "make proto" and commit the result' >&2; exit 1; }

# Compares with BASE. Skipped while BASE has no proto files yet.
BASE ?= origin/master
.PHONY: proto-breaking
proto-breaking: ## Fail when the proto files break clients built from BASE
	@if [ -z "$$(git ls-tree $(BASE) -- proto)" ]; then echo "$(BASE) has no proto files, nothing to compare"; \
	else $(BUF) breaking --against '.git#ref=$(BASE)'; fi

# --- Local environment --------------------------------------------------------

.PHONY: env
env: ## Create .env with random local passwords
	@scripts/gen-env.sh

.PHONY: keys
keys: ## Create the local key pair for access tokens
	@scripts/gen-keys.sh

.PHONY: certs
certs: ## Create local mTLS certificates, used with LOCAL_MTLS=true
	@scripts/gen-certs.sh

.PHONY: up
up: env ## Start local dependencies and create Kafka topics
	docker compose up -d --wait
	@set -a && . ./.env && set +a && go run ./tools/topics

.PHONY: dlq-list dlq-replay
dlq-list: ## Count dead letters, or list those of GROUP
	@set -a && . ./.env && set +a && go run ./tools/dlq list $(if $(GROUP),"$(GROUP)")

dlq-replay: ## Hand the dead letters of GROUP to that consumer group again
	@test -n "$(GROUP)" || { echo "GROUP is required, see make dlq-list" >&2; exit 1; }
	@set -a && . ./.env && set +a && go run ./tools/dlq replay "$(GROUP)"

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

.PHONY: run-auth run-user run-event run-booking run-payment
run-auth run-user run-event run-booking run-payment: run-%: ## Run a service on the host, for example run-auth
	@mkdir -p bin && go build -ldflags "$(LDFLAGS)" -o bin/$*-service ./services/$*-service/cmd
	@exec scripts/with-env.sh $* app bin/$*-service

.PHONY: run-fakepay
run-fakepay: ## Run the simulated payment provider on the host
	@mkdir -p bin && go build -o bin/fakepay ./tools/fakepay
	@exec scripts/with-env.sh fakepay app bin/fakepay

.PHONY: run-gateway
run-gateway: ## Run the gateway on the host
	@mkdir -p bin && go build -ldflags "$(LDFLAGS)" -o bin/gateway ./services/gateway/cmd
	@exec scripts/with-env.sh gateway app bin/gateway

# Emails are chosen by users. The value only reaches the shell as an environment
# variable, and make does not expand it, so it cannot run commands.
override export EMAIL := $(value EMAIL)

.PHONY: grant-organizer revoke-organizer
grant-organizer revoke-organizer: ## Change the role of the user with EMAIL, asks first
	@test -n "$$EMAIL" || { echo "EMAIL is required, for example EMAIL=budi@example.com" >&2; exit 1; }
	@scripts/with-env.sh auth app go run ./services/auth-service/cmd/admin $@ "$$EMAIL"

override export ID := $(value ID)
override export OPERATOR := $(value OPERATOR)
override export REASON := $(value REASON)

.PHONY: payment-retry-refund payment-refund-review
payment-retry-refund payment-refund-review: payment-%: ## Decide about the refund of payment ID, needs OPERATOR and REASON
	@test -n "$$ID" && test -n "$$OPERATOR" && test -n "$$REASON" || { echo "ID, OPERATOR and REASON are required" >&2; exit 1; }
	@scripts/with-env.sh payment app go run ./services/payment-service/cmd/admin $* "$$ID" "$$OPERATOR" "$$REASON"
