SHELL := /bin/bash
export PATH := $(HOME)/.local/toolchains/go/bin:$(HOME)/.local/toolchains/node/bin:$(PATH)
GO ?= go
COMPOSE ?= docker compose
RACE ?= -race
PG_DSN ?= postgres://workflow:workflow@localhost:5432/workflow?sslmode=disable
MONGO_URI ?= mongodb://localhost:27017/?directConnection=true
WEB := web/workflow-editor

.PHONY: up down reset ps logs build run-memory run-pg run-mongo receiver fmt fmt-check vet lint test test-pg test-mongo test-integration e2e e2e-pg e2e-mongo e2e-memory web-install web-dev web-build web-test web-typecheck ci demo proxy proxy-down

up:
	$(COMPOSE) up -d --wait postgres mongo
down:
	$(COMPOSE) down
reset:
	$(COMPOSE) down -v
ps:
	$(COMPOSE) ps
logs:
	$(COMPOSE) logs -f

build:
	$(GO) build -o bin/server ./cmd/server && $(GO) build -o bin/webhook-receiver ./cmd/webhook-receiver

run-memory:
	DB_DRIVER=memory $(GO) run ./cmd/server
run-pg:
	DB_DRIVER=postgres POSTGRES_DSN='$(PG_DSN)' $(GO) run ./cmd/server
run-mongo:
	DB_DRIVER=mongo MONGO_URI='$(MONGO_URI)' $(GO) run ./cmd/server
receiver:
	WEBHOOK_SECRET=dev-secret $(GO) run ./cmd/webhook-receiver

fmt:
	gofmt -w .
fmt-check:
	test -z "$$(gofmt -l .)"
vet:
	$(GO) vet ./...
lint: fmt-check vet
	! grep -rlE 'jackc/pgx|mongo-driver' --include=*.go internal | grep -vE 'internal/(adapters/(postgres|mongodb)|deps)/'

test:
	$(GO) test $(RACE) -count=1 ./...
test-pg: up
	TEST_POSTGRES_DSN='$(PG_DSN)' REQUIRE_INTEGRATION=1 $(GO) test $(RACE) -count=1 ./internal/adapters/postgres/...
test-mongo: up
	TEST_MONGO_URI='$(MONGO_URI)' REQUIRE_INTEGRATION=1 $(GO) test $(RACE) -count=1 ./internal/adapters/mongodb/...
test-integration: test-pg test-mongo

e2e: up
	E2E_DRIVERS=postgres,mongo E2E_POSTGRES_DSN='$(PG_DSN)' E2E_MONGO_URI='$(MONGO_URI)' $(GO) test $(RACE) -tags e2e -count=1 -v -timeout 10m ./test/e2e/...
e2e-pg: up
	E2E_DRIVERS=postgres E2E_POSTGRES_DSN='$(PG_DSN)' $(GO) test $(RACE) -tags e2e -count=1 -v -timeout 10m ./test/e2e/...
e2e-mongo: up
	E2E_DRIVERS=mongo E2E_MONGO_URI='$(MONGO_URI)' $(GO) test $(RACE) -tags e2e -count=1 -v -timeout 10m ./test/e2e/...
e2e-memory:
	E2E_DRIVERS=memory $(GO) test $(RACE) -tags e2e -count=1 -v -timeout 10m ./test/e2e/...

web-install:
	cd $(WEB) && (test -f package-lock.json && npm ci || npm install)
web-dev:
	cd $(WEB) && npm run dev
web-build:
	cd $(WEB) && npm run build
web-test:
	cd $(WEB) && npm test
web-typecheck:
	cd $(WEB) && npm run typecheck

# Host app demo (needs the engine running with WEBHOOK_URL=http://localhost:3000/webhooks WEBHOOK_SECRET=dev-secret)
demo:
	cd examples/host-app && (test -d node_modules || npm install) && npm start

# nginx on :8088 -> editor (/), engine (/v1), demo (/demo/)
proxy:
	$(COMPOSE) --profile proxy up -d nginx
proxy-down:
	$(COMPOSE) --profile proxy stop nginx

ci: lint test test-integration web-typecheck web-test web-build e2e
