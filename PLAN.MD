# PLAN.MD: Visual Workflow & Approval Engine, Implementation Plan

> This plan is the single source of truth for every implementing agent. Section 2 (Frozen Contracts) is created by the coordinator in WP0 before any parallel work starts. An agent may not change a frozen file. If a contract needs to change, the agent asks the coordinator, who changes it on `main` and tells every agent.
>
> Go module: `github.com/faizulg/workflow-engine`

---

## 0. Global Rules for All Agents

1. **Ownership.** Each work package (WP) owns a set of directories. You may only create or modify files inside the directories you own. You may read anything.
2. **go.mod / go.sum are owned by the coordinator.** Do not run `go get` or `go mod tidy`. WP0 already includes every dependency through `internal/deps/deps.go`. If you need a new dependency, ask the coordinator.
3. **Isolation.** Each agent works in its own git worktree and branch (`git worktree add ../wf-wpN -b wpN main`). The coordinator merges. Because ownership is disjoint, merges are conflict-free. When you are told that an upstream WP has merged, pull `main` with `git merge main`.
4. **No vendor types outside adapters.** `pgx`, `pgconn`, and `bson`/`mongo` imports are allowed only in `internal/adapters/postgres` and `internal/adapters/mongodb`. A grep check enforces this in `make lint`.
5. **Timestamps.** All timestamps are produced by the engine as `clock().UTC().Truncate(time.Millisecond)`, because MongoDB only stores milliseconds. Stores must return UTC times.
6. **Logging.** Use `log/slog`. Errors use stdlib `errors` with `%w` wrapping. Tests may use `github.com/stretchr/testify/require`.
7. **Definition of done** for every Go WP: `go build ./... && go vet ./... && gofmt -l .` produces no output, and the WP's own test command (listed in the WP) passes.
8. **Integration tests** read `TEST_POSTGRES_DSN` / `TEST_MONGO_URI`. They call `t.Skip` when the variable is unset, unless `REQUIRE_INTEGRATION=1`, in which case they call `t.Fatal`. This prevents a false green.

---

## 1. Repository Layout, Dependencies, Infrastructure

### 1.1 Final layout (owner in brackets)

```
workflow-engine/
├── go.mod, go.sum                               [WP0]
├── Makefile                                     [WP0]
├── docker-compose.yml                           [WP0]  (the `server` service block is added by WP6)
├── Dockerfile                                   [WP6]
├── .env.example, .gitignore                     [WP0]
├── README.md                                    [WP0 skeleton, WP8 final]
├── REQUIREMENTS.MD, PLAN.MD                     [coordinator]
├── examples/
│   └── customs_clearance.json                   [WP0]
├── cmd/
│   ├── server/main.go                           [WP6]
│   └── webhook-receiver/main.go                 [WP8]
├── internal/
│   ├── deps/deps.go                             [WP0]  //go:build tools; blank imports pin deps
│   ├── domain/                                  [WP0, frozen]
│   │   ├── domain.go       (spec types plus 2 additive fields)
│   │   ├── events.go       (event/audit constants, EventPayload)
│   │   └── helpers.go      (RoundKey, RequiredApprovals, FindState, ...)
│   ├── ports/                                   [WP0, frozen]
│   │   ├── errors.go
│   │   └── store.go
│   ├── ids/ids.go                               [WP0]
│   ├── rules/                                   [WP1]
│   │   ├── evaluator.go        [WP0, frozen interface]
│   │   ├── cel_evaluator.go    (WP0 stub, WP1 implements)
│   │   └── cel_evaluator_test.go
│   ├── definition/                              [WP1]
│   │   ├── issues.go           [WP0, frozen types]
│   │   ├── validator.go        (WP0 stub, WP1 implements)
│   │   ├── normalize.go
│   │   └── validator_test.go
│   ├── engine/                                  [WP2]
│   │   ├── types.go            [WP0, frozen]
│   │   ├── service.go          [WP0, frozen interface]
│   │   ├── engine.go           (WP0 stub: New + methods returning ErrNotImplemented)
│   │   ├── definitions.go, instances.go, executor.go, available.go
│   │   ├── quorum.go, context_merge.go, payload.go, retry.go
│   │   └── *_test.go
│   ├── storetest/                               [WP3]  shared contract suite
│   │   ├── suite.go, workflow_tests.go, outbox_tests.go, fixtures.go
│   ├── adapters/
│   │   ├── memory/                              [WP3]  store.go, store_test.go
│   │   ├── postgres/                            [WP4]  (store.go stub from WP0)
│   │   │   ├── store.go, migrate.go, migrations/0001_init.sql
│   │   │   ├── definitions.go, instances.go, outbox.go, errors.go
│   │   │   └── store_integration_test.go
│   │   └── mongodb/                             [WP5]  (store.go stub from WP0)
│   │       ├── store.go, indexes.go, docs.go, normalize.go
│   │       ├── definitions.go, instances.go, outbox.go, errors.go
│   │       └── store_integration_test.go
│   ├── outbox/                                  [WP6]  relay.go, sender.go, signature.go, backoff.go, tests
│   ├── api/                                     [WP6]  server.go, middleware.go, errors.go,
│   │                                                   handlers_workflows.go, handlers_instances.go, tests
│   └── config/config.go                         [WP6]
├── test/e2e/                                    [WP8]  //go:build e2e
│   ├── main_test.go, scenario_test.go, receiver.go, client.go
└── web/workflow-editor/                         [WP7]
    ├── package.json, package-lock.json, vite.config.ts, tsconfig.json, tsconfig.node.json, index.html
    └── src/
        ├── main.tsx, App.tsx                    (demo host page)
        ├── index.ts                             (library entry: export WorkflowEditor, types, serializer)
        ├── types/workflow.ts                    (frozen content in §2.7)
        ├── serializer/serializer.ts, layout.ts, graphChecks.ts, *.test.ts
        ├── components/WorkflowEditor.tsx, StateNode.tsx, TransitionEdge.tsx,
        │   StateDrawer.tsx, TransitionDrawer.tsx, GuardExpressionInput.tsx,
        │   RolesInput.tsx, PostActionsEditor.tsx, Toolbar.tsx, IssuesPanel.tsx
        ├── api/client.ts
        ├── hooks/useCelValidation.ts
        ├── fixtures/customs_clearance.json      (copy of examples/)
        └── test/setup.ts                        (ResizeObserver/DOMMatrix mocks)
```

### 1.2 go.mod

```
module github.com/faizulg/workflow-engine

go 1.2X   // set to the installed `go version` minor; must be >= 1.22 (ServeMux method patterns)

require (
    github.com/google/cel-go            latest   // if `go get` resolves a redirected path (cel-expr), use what it resolves
    github.com/jackc/pgx/v5             latest   // pgxpool, pgconn
    go.mongodb.org/mongo-driver/v2      latest
    github.com/google/uuid              latest   // UUIDv7
    github.com/stretchr/testify         latest   // tests only
)
```

There is no HTTP router dependency. Use stdlib `net/http.ServeMux` patterns such as `"POST /v1/instances/{instance_id}/transitions/{transition_id}"`. There is no migration library either: use embedded SQL plus a tiny runner.

`internal/deps/deps.go`:
```go
//go:build tools

package deps

import (
	_ "github.com/google/cel-go/cel"
	_ "github.com/google/cel-go/ext"
	_ "github.com/google/uuid"
	_ "github.com/jackc/pgx/v5"
	_ "github.com/jackc/pgx/v5/pgconn"
	_ "github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/stretchr/testify/require"
	_ "go.mongodb.org/mongo-driver/v2/bson"
	_ "go.mongodb.org/mongo-driver/v2/mongo"
	_ "go.mongodb.org/mongo-driver/v2/mongo/options"
	_ "go.mongodb.org/mongo-driver/v2/mongo/readconcern"
	_ "go.mongodb.org/mongo-driver/v2/mongo/writeconcern"
)
```
The coordinator runs `go get <each>@latest && go mod tidy` once. `go mod tidy` honours all build tags, so these dependencies stay pinned.

### 1.3 docker-compose.yml

```yaml
name: workflow-engine
services:
  postgres:
    image: postgres:16-alpine
    environment:
      POSTGRES_USER: workflow
      POSTGRES_PASSWORD: workflow
      POSTGRES_DB: workflow
    ports: ["${POSTGRES_PORT:-5432}:5432"]
    healthcheck:
      test: ["CMD-SHELL", "pg_isready -U workflow -d workflow"]
      interval: 2s
      timeout: 3s
      retries: 30
    volumes: [pgdata:/var/lib/postgresql/data]

  mongo:
    image: mongo:7.0
    command: ["mongod", "--replSet", "rs0", "--bind_ip_all", "--port", "27017"]
    ports: ["${MONGO_PORT:-27017}:27017"]
    healthcheck:
      # Initiates the single-node replica set on first run; healthy only once PRIMARY.
      test:
        - CMD
        - mongosh
        - --quiet
        - --eval
        - "try { rs.status() } catch (e) { rs.initiate({_id:'rs0',members:[{_id:0,host:'localhost:27017'}]}) }; quit(db.hello().isWritablePrimary ? 0 : 1)"
      interval: 2s
      timeout: 5s
      retries: 40
      start_period: 5s
    volumes: [mongodata:/data/db]

  # Added by WP6 (profile so `make up` starts only the databases)
  server:
    profiles: ["app"]
    build: .
    environment:
      DB_DRIVER: ${DB_DRIVER:-postgres}
      POSTGRES_DSN: postgres://workflow:workflow@postgres:5432/workflow?sslmode=disable
      MONGO_URI: mongodb://mongo:27017/?directConnection=true
      WEBHOOK_URL: ${WEBHOOK_URL:-}
      WEBHOOK_SECRET: ${WEBHOOK_SECRET:-dev-secret}
    ports: ["8080:8080"]
    depends_on:
      postgres: {condition: service_healthy}
      mongo: {condition: service_healthy}

volumes: {pgdata: {}, mongodata: {}}
```

Notes:
- Clients always connect with `directConnection=true`. The replica-set member host is `localhost:27017` inside the container, so topology discovery from the host or from other containers would fail. A direct connection to the primary still supports transactions.
- Mongo runs without auth in dev. Auth plus a replica set needs a keyfile, which is out of scope.

### 1.4 Makefile targets

```make
SHELL := /bin/bash
GO ?= go
COMPOSE ?= docker compose
RACE ?= -race            # set RACE= if gcc/cgo is unavailable
PG_DSN ?= postgres://workflow:workflow@localhost:5432/workflow?sslmode=disable
MONGO_URI ?= mongodb://localhost:27017/?directConnection=true
WEB := web/workflow-editor
```

| Target | Command / purpose |
|---|---|
| `up` | `$(COMPOSE) up -d --wait postgres mongo` |
| `down` / `reset` | `$(COMPOSE) down` / `$(COMPOSE) down -v` |
| `ps`, `logs` | compose ps / logs -f |
| `build` | `go build -o bin/server ./cmd/server && go build -o bin/webhook-receiver ./cmd/webhook-receiver` |
| `run-memory` / `run-pg` / `run-mongo` | `DB_DRIVER=memory|postgres|mongo go run ./cmd/server` (with DSN env) |
| `receiver` | `WEBHOOK_SECRET=dev-secret go run ./cmd/webhook-receiver` (listens on :9090) |
| `fmt` / `fmt-check` | `gofmt -w .` / `test -z "$$(gofmt -l .)"` |
| `vet` | `go vet ./...` |
| `lint` | `fmt-check vet` plus the vendor-leak grep: `! grep -rlE 'jackc/pgx|mongo-driver' --include=*.go internal \| grep -vE 'internal/(adapters/(postgres\|mongodb)\|deps)/'` |
| `test` | `go test $(RACE) -count=1 ./...` (integration tests self-skip) |
| `test-pg` | `up` then `TEST_POSTGRES_DSN=$(PG_DSN) REQUIRE_INTEGRATION=1 go test $(RACE) -count=1 ./internal/adapters/postgres/...` |
| `test-mongo` | same with `TEST_MONGO_URI=$(MONGO_URI)` and `./internal/adapters/mongodb/...` |
| `test-integration` | `test-pg test-mongo` |
| `e2e` | `up` then `E2E_DRIVERS=postgres,mongo E2E_POSTGRES_DSN=$(PG_DSN) E2E_MONGO_URI=$(MONGO_URI) go test -tags e2e -count=1 -v -timeout 10m ./test/e2e/...` |
| `e2e-pg` / `e2e-mongo` | same with a single driver |
| `web-install` | `cd $(WEB) && npm ci` (or `npm install` the first time) |
| `web-dev` / `web-build` / `web-test` / `web-typecheck` | `npm run dev` / `npm run build` / `npm test` / `npm run typecheck` |
| `ci` | `lint test test-integration web-typecheck web-test web-build e2e` |

### 1.5 Server configuration (env), implemented by WP6 in `internal/config`

| Var | Default | Notes |
|---|---|---|
| `HTTP_ADDR` | `:8080` | |
| `DB_DRIVER` | `postgres` | `postgres` \| `mongo` \| `memory` (memory is for editor dev and demos) |
| `AUTO_MIGRATE` | `true` | calls `store.Init` on boot |
| `POSTGRES_DSN` | `postgres://workflow:workflow@localhost:5432/workflow?sslmode=disable` | |
| `POSTGRES_SCHEMA` | `` (public) | non-empty: create schema if missing and set `search_path` (used by e2e isolation) |
| `MONGO_URI` | `mongodb://localhost:27017/?directConnection=true` | |
| `MONGO_DATABASE` | `workflow` | |
| `API_TOKEN` | `` | non-empty: require `Authorization: Bearer <token>` on `/v1/*` |
| `REQUIRE_TENANT` | `false` | true: `X-Tenant-ID` is mandatory (400 otherwise) |
| `CORS_ALLOWED_ORIGINS` | `http://localhost:5173` | comma-separated, `*` allowed |
| `ENGINE_MAX_RETRIES` | `5` | |
| `WEBHOOK_URL` | `` | empty: relay not started (messages stay PENDING; log a warning) |
| `WEBHOOK_SECRET` | `` | required when `WEBHOOK_URL` is set |
| `WEBHOOK_TIMEOUT` | `10s` | |
| `OUTBOX_POLL_INTERVAL` | `1s` | |
| `OUTBOX_BATCH_SIZE` | `20` | |
| `OUTBOX_LEASE` | `30s` | must be greater than `WEBHOOK_TIMEOUT` (validated) |
| `OUTBOX_CONCURRENCY` | `4` | parallel sends per batch |
| `OUTBOX_MAX_ATTEMPTS` | `8` | stamped into new messages by the engine |
| `OUTBOX_BACKOFF_BASE` / `OUTBOX_BACKOFF_MAX` | `1s` / `5m` | |
| `LOG_LEVEL` | `info` | |

`.env.example` (WP0) lists all of these.

---

## 2. Frozen Shared Contracts (created by the coordinator in WP0)

### 2.1 `internal/domain/domain.go`

This is the spec's types verbatim, plus two additive fields marked `ADDITION` (justified in §5, items A1 and A5).

```go
package domain

import "time"

type StateType string

const (
	StateInitial      StateType = "INITIAL"
	StateIntermediate StateType = "INTERMEDIATE"
	StateFinal        StateType = "FINAL"
)

type ApprovalStrategy string

const (
	ApprovalAnyOne ApprovalStrategy = "ANY_ONE"
	ApprovalAll    ApprovalStrategy = "ALL"
	ApprovalQuorum ApprovalStrategy = "QUORUM"
)

type VoteDecision string

const (
	VoteApprove VoteDecision = "APPROVE"
	VoteReject  VoteDecision = "REJECT"
)

type InstanceStatus string

const (
	StatusActive          InstanceStatus = "ACTIVE"
	StatusPendingApproval InstanceStatus = "PENDING_APPROVAL"
	StatusCompleted       InstanceStatus = "COMPLETED"
	StatusRejected        InstanceStatus = "REJECTED"
)

type StateSpec struct {
	ID       string         `json:"id"`
	Label    string         `json:"label"`
	Type     StateType      `json:"type"`
	Category string         `json:"category,omitempty"`
	Meta     map[string]any `json:"meta,omitempty"`
}

type ApprovalConfig struct {
	Required            bool             `json:"required"`
	Strategy            ApprovalStrategy `json:"strategy,omitempty"`
	MinApprovals        int              `json:"min_approvals,omitempty"`
	PreventSelfApproval bool             `json:"prevent_self_approval,omitempty"`
	EligibleCount       int              `json:"eligible_count,omitempty"`
	// ADDITION: optional state to move to when a REJECT vote is cast.
	// Empty => current_state stays at the transition's From; status becomes REJECTED either way.
	RejectState string `json:"reject_state,omitempty"`
}

type PostActionSpec struct {
	Type   string         `json:"type"`
	Target string         `json:"target,omitempty"`
	Config map[string]any `json:"config,omitempty"`
}

type TransitionSpec struct {
	ID              string           `json:"id"`
	Name            string           `json:"name"`
	From            string           `json:"from"`
	To              string           `json:"to"`
	AllowedRoles    []string         `json:"allowed_roles"`
	GuardExpression string           `json:"guard_expression,omitempty"`
	ApprovalConfig  ApprovalConfig   `json:"approval_config"`
	PostActions     []PostActionSpec `json:"post_actions,omitempty"`
}

type WorkflowDefinition struct {
	WorkflowID   string           `json:"workflow_id"`
	TenantID     string           `json:"tenant_id,omitempty"`
	Version      int              `json:"version"`
	Name         string           `json:"name,omitempty"`
	InitialState string           `json:"initial_state"`
	States       []StateSpec      `json:"states"`
	Transitions  []TransitionSpec `json:"transitions"`
	CreatedAt    time.Time        `json:"created_at"`
}

type ApprovalVote struct {
	VoteID       string       `json:"vote_id"`
	InstanceID   string       `json:"instance_id"`
	TransitionID string       `json:"transition_id"`
	FromState    string       `json:"from_state"`
	RoundKey     string       `json:"round_key"`
	ActorID      string       `json:"actor_id"`
	Roles        []string     `json:"roles"`
	Decision     VoteDecision `json:"decision"`
	Comment      string       `json:"comment,omitempty"`
	VotedAt      time.Time    `json:"voted_at"`
}

type WorkflowInstance struct {
	InstanceID      string         `json:"instance_id"`
	TenantID        string         `json:"tenant_id,omitempty"`
	EntityType      string         `json:"entity_type,omitempty"`
	EntityID        string         `json:"entity_id,omitempty"`
	WorkflowID      string         `json:"workflow_id"`
	WorkflowVersion int            `json:"workflow_version"`
	CurrentState    string         `json:"current_state"`
	Status          InstanceStatus `json:"status"`
	Version         int64          `json:"version"` // starts at 1 on create; +1 per commit
	// ADDITION: incremented by the engine every time CurrentState changes (including self-loops).
	// Scopes approval rounds so re-entering a state starts a fresh round. Starts at 0.
	StateSeq      int64          `json:"state_seq"`
	CreatedBy     string         `json:"created_by"`
	Votes         []ApprovalVote `json:"votes,omitempty"` // ALL votes of the instance, ordered by (voted_at, vote_id)
	EntityContext map[string]any `json:"entity_context,omitempty"`
	CreatedAt     time.Time      `json:"created_at"`
	UpdatedAt     time.Time      `json:"updated_at"`
}

type AuditEntry struct {
	EventID      string         `json:"event_id"`
	InstanceID   string         `json:"instance_id"`
	WorkflowID   string         `json:"workflow_id"`
	Version      int            `json:"workflow_version"`
	TransitionID string         `json:"transition_id,omitempty"`
	FromState    string         `json:"from_state"`
	ToState      string         `json:"to_state"`
	ActorID      string         `json:"actor_id"`
	Action       string         `json:"action"`
	Outcome      string         `json:"outcome"` // = resulting InstanceStatus string
	Details      map[string]any `json:"details,omitempty"`
	OccurredAt   time.Time      `json:"occurred_at"`
}

type OutboxStatus string

const (
	OutboxPending    OutboxStatus = "PENDING"
	OutboxProcessing OutboxStatus = "PROCESSING"
	OutboxSent       OutboxStatus = "SENT"
	OutboxFailed     OutboxStatus = "FAILED"
)

type OutboxMessage struct {
	MessageID   string       `json:"message_id"`
	InstanceID  string       `json:"instance_id"`
	EventType   string       `json:"event_type"`
	Payload     []byte       `json:"payload"` // JSON-encoded domain.EventPayload
	Status      OutboxStatus `json:"status"`
	Attempts    int          `json:"attempts"`
	MaxAttempts int          `json:"max_attempts"`
	NextRetryAt time.Time    `json:"next_retry_at"`
	LockedUntil *time.Time   `json:"locked_until,omitempty"`
	LastError   string       `json:"last_error,omitempty"`
	CreatedAt   time.Time    `json:"created_at"`
	UpdatedAt   time.Time    `json:"updated_at"`
}
```

### 2.2 `internal/domain/events.go`

```go
package domain

import "time"

const (
	EventInstanceCreated     = "workflow.instance.created"
	EventTransitionCompleted = "workflow.transition.completed"
	EventTransitionRejected  = "workflow.transition.rejected"
	EventVoteRecorded        = "workflow.vote.recorded"
)

const (
	AuditActionCreated      = "CREATED"
	AuditActionTransitioned = "TRANSITIONED"
	AuditActionVoteRecorded = "VOTE_RECORDED"
	AuditActionRejected     = "REJECTED"
)

const (
	PostActionWebhook = "WEBHOOK"
	PostActionEvent   = "EVENT"
)

const DefaultOutboxMaxAttempts = 8

// EventPayload is the JSON body of every outbox message / webhook.
type EventPayload struct {
	EventID    string           `json:"event_id"` // == OutboxMessage.MessageID == X-Event-ID
	EventType  string           `json:"event_type"`
	OccurredAt time.Time        `json:"occurred_at"`
	TenantID   string           `json:"tenant_id,omitempty"`
	Instance   EventInstance    `json:"instance"`
	Transition *EventTransition `json:"transition,omitempty"` // nil for instance.created
	Actor      EventActor       `json:"actor"`
	Vote       *EventVote       `json:"vote,omitempty"`
	Approval   *EventApproval   `json:"approval,omitempty"`
	PostAction *PostActionSpec  `json:"post_action,omitempty"` // set only on post-action derived events
}

type EventInstance struct {
	InstanceID      string         `json:"instance_id"`
	WorkflowID      string         `json:"workflow_id"`
	WorkflowVersion int            `json:"workflow_version"`
	EntityType      string         `json:"entity_type,omitempty"`
	EntityID        string         `json:"entity_id,omitempty"`
	CurrentState    string         `json:"current_state"` // after commit
	Status          InstanceStatus `json:"status"`        // after commit
	Version         int64          `json:"version"`       // after commit (ExpectedVersion+1)
}

type EventTransition struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	From string `json:"from"`
	To   string `json:"to"` // for rejected: reject target (or From when none)
}

type EventActor struct {
	ID    string   `json:"id"`
	Roles []string `json:"roles"`
}

type EventVote struct {
	VoteID   string       `json:"vote_id"`
	Decision VoteDecision `json:"decision"`
	Comment  string       `json:"comment,omitempty"`
	RoundKey string       `json:"round_key"`
}

type EventApproval struct {
	Strategy           ApprovalStrategy `json:"strategy"`
	ApproveCount       int              `json:"approve_count"`
	RequiredApprovals  int              `json:"required_approvals"`
	RemainingApprovals int              `json:"remaining_approvals"`
}
```

### 2.3 `internal/domain/helpers.go`

```go
package domain

import "fmt"

func (s InstanceStatus) IsTerminal() bool { return s == StatusCompleted || s == StatusRejected }

// RoundKey format: "<from>:<transition_id>:<workflow_version>:<state_seq>"
func RoundKey(from, transitionID string, workflowVersion int, stateSeq int64) string {
	return fmt.Sprintf("%s:%s:%d:%d", from, transitionID, workflowVersion, stateSeq)
}

// RequiredApprovals: ANY_ONE/"" => 1; QUORUM => max(1, MinApprovals); ALL => EligibleCount (0 => never met).
func RequiredApprovals(c ApprovalConfig) int {
	switch c.Strategy {
	case ApprovalQuorum:
		if c.MinApprovals < 1 {
			return 1
		}
		return c.MinApprovals
	case ApprovalAll:
		return c.EligibleCount
	default:
		return 1
	}
}

func QuorumMet(c ApprovalConfig, approveCount int) bool {
	req := RequiredApprovals(c)
	return req > 0 && approveCount >= req
}

func (d WorkflowDefinition) FindState(id string) (StateSpec, bool) {
	for _, s := range d.States {
		if s.ID == id {
			return s, true
		}
	}
	return StateSpec{}, false
}

func (d WorkflowDefinition) FindTransition(id string) (TransitionSpec, bool) {
	for _, t := range d.Transitions {
		if t.ID == id {
			return t, true
		}
	}
	return TransitionSpec{}, false
}
```

### 2.4 `internal/ports/errors.go` and `internal/ports/store.go`

```go
package ports

import "errors"

var (
	ErrNotFound        = errors.New("not found")
	ErrVersionConflict = errors.New("optimistic version conflict")
	ErrDuplicateVote   = errors.New("actor already voted in current approval round")
	ErrInvalidState    = errors.New("invalid state or transition")
	ErrForbidden       = errors.New("actor not permitted")
	ErrGuardFailed     = errors.New("guard condition not satisfied")
	// ADDITION: unique-key collisions that are not votes (definition (workflow_id,version), instance_id, message_id).
	ErrAlreadyExists = errors.New("already exists")
)
```

```go
package ports

import (
	"context"
	"time"

	"github.com/faizulg/workflow-engine/internal/domain"
)

type TransitionCommit struct {
	ExpectedVersion int64
	Instance        domain.WorkflowInstance // mutable fields used: CurrentState, Status, StateSeq, EntityContext, UpdatedAt
	AppendedVote    *domain.ApprovalVote
	Audit           domain.AuditEntry
	Outbox          []domain.OutboxMessage
}

type WorkflowStore interface {
	// ErrAlreadyExists on duplicate (workflow_id, version).
	CreateDefinition(ctx context.Context, def domain.WorkflowDefinition) error
	// ErrNotFound if missing.
	GetDefinition(ctx context.Context, workflowID string, version int) (domain.WorkflowDefinition, error)
	// Highest version; ErrNotFound if none.
	GetLatestDefinition(ctx context.Context, workflowID string) (domain.WorkflowDefinition, error)

	// Atomic: instance + audit + outbox. ErrAlreadyExists on duplicate instance_id;
	// ErrNotFound if (workflow_id, workflow_version) definition does not exist. Nothing persisted on error.
	CreateInstance(ctx context.Context, inst domain.WorkflowInstance, audit domain.AuditEntry, outbox []domain.OutboxMessage) error
	// Includes ALL votes ordered by (voted_at, vote_id). ErrNotFound if missing.
	GetInstance(ctx context.Context, instanceID string) (domain.WorkflowInstance, error)
	// Ordered by (created_at, instance_id). Empty slice (no error) when none.
	ListInstancesByEntity(ctx context.Context, entityType, entityID string) ([]domain.WorkflowInstance, error)
	// Ordered by (occurred_at, event_id). Empty slice (no error) when none.
	GetAuditTrail(ctx context.Context, instanceID string) ([]domain.AuditEntry, error)

	// Atomic. Contract:
	//  - instance missing                        -> ErrNotFound
	//  - stored version != ExpectedVersion        -> ErrVersionConflict
	//  - AppendedVote (instance,round_key,actor) exists -> ErrDuplicateVote
	//  - on any error nothing is persisted.
	//  - persists only mutable fields (current_state, status, state_seq, entity_context, updated_at),
	//    sets version = ExpectedVersion+1, inserts vote/audit/outbox.
	//  - returns the full persisted instance (incl. all votes), identical to a subsequent GetInstance.
	CommitTransition(ctx context.Context, cmd TransitionCommit) (domain.WorkflowInstance, error)
}

type OutboxStore interface {
	// Claims up to batchSize messages where (status=PENDING AND next_retry_at<=now) OR
	// (status=PROCESSING AND locked_until<=now), ordered by next_retry_at ASC.
	// Sets status=PROCESSING, locked_until=now+lease, updated_at=now. A message is never
	// handed to two concurrent claimers within one lease (SKIP LOCKED semantics).
	ClaimPending(ctx context.Context, batchSize int, leaseDuration time.Duration, now time.Time) ([]domain.OutboxMessage, error)
	// All Mark* apply only when status=PROCESSING (else ErrNotFound); all increment attempts by 1
	// and clear locked_until.
	MarkSent(ctx context.Context, messageID string, now time.Time) error                                     // -> SENT
	MarkRetry(ctx context.Context, messageID string, nextRetryAt time.Time, lastErr string, now time.Time) error // -> PENDING
	MarkFailed(ctx context.Context, messageID string, lastErr string, now time.Time) error                   // -> FAILED
}

// ADDITION: inspection (used by storetest, admin/debug).
type OutboxReader interface {
	GetOutboxMessage(ctx context.Context, messageID string) (domain.OutboxMessage, error) // ErrNotFound
}

// ADDITION: what every adapter returns from its constructor.
type Store interface {
	WorkflowStore
	OutboxStore
	OutboxReader
	Init(ctx context.Context) error  // idempotent: migrations (pg) / collections+indexes (mongo)
	Ping(ctx context.Context) error
	Close(ctx context.Context) error
}
```

### 2.5 Adapter constructors (WP0 creates the stubs; adapter WPs implement them)

```go
// internal/adapters/postgres/store.go
package postgres
type Config struct {
	DSN      string
	Schema   string // optional: created in Init if missing; set as search_path on every conn
	MaxConns int32  // 0 => pgxpool default
}
func Open(ctx context.Context, cfg Config) (ports.Store, error) // stub: return nil, errors.New("postgres adapter: not implemented")

// internal/adapters/mongodb/store.go
package mongodb
type Config struct {
	URI      string
	Database string
}
func Open(ctx context.Context, cfg Config) (ports.Store, error) // stub likewise

// internal/adapters/memory/store.go  (WP3; no stub needed, merged first)
package memory
func New() *Store // *Store implements ports.Store
```

### 2.6 `internal/ids/ids.go`

```go
package ids

import "github.com/google/uuid"

const (
	PrefixInstance = "inst"
	PrefixVote     = "vote"
	PrefixEvent    = "evt" // audit event_id
	PrefixMessage  = "msg" // outbox message_id
)

// New returns "<prefix>_<uuidv7>", lexically time-ordered.
func New(prefix string) string { return prefix + "_" + uuid.Must(uuid.NewV7()).String() }
```

### 2.7 `internal/rules/evaluator.go` (frozen interface)

```go
package rules

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

var (
	ErrCompile    = errors.New("guard expression compile error")
	ErrEvaluation = errors.New("guard expression evaluation error") // runtime error or non-bool result
)

// Variables declared in the CEL environment.
//   doc, invoice, actor : dyn
//   ctx                 : map(string, dyn)  -- the full merged entity_context
var DeclaredVariables = []string{"doc", "invoice", "actor", "ctx"}

type Issue struct {
	Message string `json:"message"`
	Line    int    `json:"line,omitempty"`
	Column  int    `json:"column,omitempty"`
}

type CompileError struct {
	Expression string
	Issues     []Issue
}

func (e *CompileError) Error() string {
	msgs := make([]string, 0, len(e.Issues))
	for _, i := range e.Issues {
		msgs = append(msgs, i.Message)
	}
	return fmt.Sprintf("%s: %s", ErrCompile.Error(), strings.Join(msgs, "; "))
}
func (e *CompileError) Unwrap() error { return ErrCompile }

type ProgramKey struct {
	WorkflowID   string
	Version      int
	TransitionID string
}

func (k ProgramKey) String() string { return fmt.Sprintf("%s:v%d:%s", k.WorkflowID, k.Version, k.TransitionID) }

type Activation struct {
	EntityContext map[string]any // merged entity_context
	ActorID       string
	ActorRoles    []string
}

type Compiler interface {
	// Check parses and type-checks expr. nil, or *CompileError. Empty/whitespace => nil.
	Check(expr string) error
}

type Evaluator interface {
	Compiler
	// Evaluate: empty expr => (true, nil). Compiles and caches per (key, expr).
	// Returns (bool, nil) on success; *CompileError; or an error wrapping ErrEvaluation.
	Evaluate(ctx context.Context, key ProgramKey, expr string, act Activation) (bool, error)
}
```

WP0 stub in `cel_evaluator.go`: `func NewCELEvaluator() (*CELEvaluator, error)` returning a type whose methods return `errors.New("not implemented")`.

### 2.8 `internal/definition/issues.go` (frozen)

```go
package definition

import (
	"errors"
	"fmt"
)

var ErrInvalidDefinition = errors.New("invalid workflow definition")

type Severity string

const (
	SeverityError   Severity = "error"
	SeverityWarning Severity = "warning"
)

// Issue codes
const (
	CodeEmptyWorkflowID         = "EMPTY_WORKFLOW_ID"
	CodeInvalidID               = "INVALID_ID" // ids must match ^[A-Za-z0-9_.\-]{1,128}$
	CodeEmptyStates             = "EMPTY_STATES"
	CodeDuplicateStateID        = "DUPLICATE_STATE_ID"
	CodeInvalidStateType        = "INVALID_STATE_TYPE"
	CodeInitialStateMissing     = "INITIAL_STATE_MISSING"
	CodeInitialStateWrongType   = "INITIAL_STATE_WRONG_TYPE"
	CodeMultipleInitialStates   = "MULTIPLE_INITIAL_STATES"
	CodeNoFinalState            = "NO_FINAL_STATE"
	CodeDuplicateTransitionID   = "DUPLICATE_TRANSITION_ID"
	CodeUnknownFromState        = "UNKNOWN_FROM_STATE"
	CodeUnknownToState          = "UNKNOWN_TO_STATE"
	CodeTransitionFromFinal     = "TRANSITION_FROM_FINAL"
	CodeEmptyAllowedRoles       = "EMPTY_ALLOWED_ROLES"
	CodeInvalidStrategy         = "INVALID_STRATEGY"
	CodeQuorumMinApprovals      = "QUORUM_MIN_APPROVALS"
	CodeAllEligibleCount        = "ALL_ELIGIBLE_COUNT"
	CodeUnknownRejectState      = "UNKNOWN_REJECT_STATE"
	CodeCELCompileError         = "CEL_COMPILE_ERROR"
	CodeInvalidPostAction       = "INVALID_POST_ACTION"
	CodeUnreachableState        = "UNREACHABLE_STATE"      // warning
	CodeEmptyTransitionName     = "EMPTY_TRANSITION_NAME"  // warning
	CodeApprovalFieldsIgnored   = "APPROVAL_FIELDS_IGNORED" // warning: strategy etc. set while required=false
)

type Issue struct {
	Path     string   `json:"path"` // e.g. "transitions[1].guard_expression", "states[0].id", "initial_state"
	Code     string   `json:"code"`
	Message  string   `json:"message"`
	Severity Severity `json:"severity"`
}

type Result struct {
	Issues []Issue `json:"issues"` // never nil
}

func (r Result) Valid() bool {
	for _, i := range r.Issues {
		if i.Severity == SeverityError {
			return false
		}
	}
	return true
}

func (r Result) Err() error {
	if r.Valid() {
		return nil
	}
	return &ValidationError{Issues: r.Issues}
}

type ValidationError struct{ Issues []Issue }

func (e *ValidationError) Error() string {
	return fmt.Sprintf("%s: %d issue(s)", ErrInvalidDefinition.Error(), len(e.Issues))
}
func (e *ValidationError) Unwrap() error { return ErrInvalidDefinition }
```

WP0 stub in `validator.go`: `func Validate(def domain.WorkflowDefinition, c rules.Compiler) Result` and `func Normalize(def domain.WorkflowDefinition) domain.WorkflowDefinition`, both returning zero values.

### 2.9 `internal/engine/types.go` and `service.go` (frozen)

```go
package engine

import (
	"errors"
	"log/slog"
	"time"

	"github.com/faizulg/workflow-engine/internal/domain"
)

var (
	ErrInvalidRequest = errors.New("invalid request") // wrapped with detail: fmt.Errorf("%w: actor.id is required", ErrInvalidRequest)
	ErrNotImplemented = errors.New("not implemented")
)

type Actor struct {
	ID    string   `json:"id"`
	Roles []string `json:"roles"`
}

type CreateInstanceRequest struct {
	TenantID        string         `json:"-"`
	WorkflowID      string         `json:"workflow_id"`
	WorkflowVersion int            `json:"workflow_version,omitempty"` // 0 => latest
	EntityType      string         `json:"entity_type,omitempty"`
	EntityID        string         `json:"entity_id,omitempty"`
	CreatedBy       string         `json:"created_by"` // required
	EntityContext   map[string]any `json:"entity_context,omitempty"`
}

type ExecuteTransitionRequest struct {
	TenantID      string              `json:"-"`
	InstanceID    string              `json:"-"`
	TransitionID  string              `json:"-"`
	Actor         Actor               `json:"actor"`
	Decision      domain.VoteDecision `json:"decision,omitempty"` // "", APPROVE, REJECT
	Comment       string              `json:"comment,omitempty"`
	EntityContext map[string]any      `json:"entity_context,omitempty"`
}

type Outcome string

const (
	OutcomeTransitioned Outcome = "TRANSITIONED"
	OutcomeVoteRecorded Outcome = "VOTE_RECORDED"
	OutcomeRejected     Outcome = "REJECTED"
)

type ApprovalProgress struct {
	RoundKey           string                  `json:"round_key"`
	Strategy           domain.ApprovalStrategy `json:"strategy"`
	ApproveCount       int                     `json:"approve_count"`
	RequiredApprovals  int                     `json:"required_approvals"`
	RemainingApprovals int                     `json:"remaining_approvals"`
}

type ExecuteTransitionResult struct {
	Outcome  Outcome                 `json:"outcome"`
	Instance domain.WorkflowInstance `json:"instance"`
	Vote     *domain.ApprovalVote    `json:"vote,omitempty"`
	Approval *ApprovalProgress       `json:"approval,omitempty"`
}

type AvailableTransitionsRequest struct {
	TenantID      string         `json:"-"`
	InstanceID    string         `json:"-"`
	Actor         Actor          `json:"actor"`
	EntityContext map[string]any `json:"entity_context,omitempty"` // merged for evaluation only; never persisted
}

type AvailableTransition struct {
	ID               string                  `json:"id"`
	Name             string                  `json:"name"`
	From             string                  `json:"from"`
	To               string                  `json:"to"`
	ToLabel          string                  `json:"to_label,omitempty"`
	RequiresApproval bool                    `json:"requires_approval"`
	Strategy         domain.ApprovalStrategy `json:"strategy,omitempty"`
	GuardPassed      bool                    `json:"guard_passed"`
	AllowedDecisions []domain.VoteDecision   `json:"allowed_decisions"` // [] for non-approval transitions; never null
	Approval         *ApprovalProgress       `json:"approval,omitempty"` // only when RequiresApproval
}

type AvailableTransitionsResult struct {
	InstanceID   string                `json:"instance_id"`
	CurrentState string                `json:"current_state"`
	Status       domain.InstanceStatus `json:"status"`
	Version      int64                 `json:"version"`
	Items        []AvailableTransition `json:"items"` // never null
}

type Options struct {
	Clock             func() time.Time        // default time.Now
	NewID             func(prefix string) string // default ids.New
	MaxRetries        int                     // default 5 (total attempts = MaxRetries+1)
	RetryBaseDelay    time.Duration           // default 5ms; backoff = base*2^attempt + rand[0,base)
	OutboxMaxAttempts int                     // default domain.DefaultOutboxMaxAttempts
	Logger            *slog.Logger
}
```

```go
// service.go
package engine

import (
	"context"

	"github.com/faizulg/workflow-engine/internal/definition"
	"github.com/faizulg/workflow-engine/internal/domain"
)

// Service is what the API layer depends on. tenantID "" means "no tenant scoping".
type Service interface {
	CreateWorkflow(ctx context.Context, tenantID string, def domain.WorkflowDefinition) (domain.WorkflowDefinition, error)
	PublishVersion(ctx context.Context, tenantID, workflowID string, def domain.WorkflowDefinition) (domain.WorkflowDefinition, error)
	GetDefinition(ctx context.Context, tenantID, workflowID string, version int) (domain.WorkflowDefinition, error) // 0 => latest
	ValidateDefinition(ctx context.Context, def domain.WorkflowDefinition) definition.Result
	ValidateExpression(ctx context.Context, expr string) error // nil or *rules.CompileError

	CreateInstance(ctx context.Context, req CreateInstanceRequest) (domain.WorkflowInstance, error)
	GetInstance(ctx context.Context, tenantID, instanceID string) (domain.WorkflowInstance, error)
	ListInstancesByEntity(ctx context.Context, tenantID, entityType, entityID string) ([]domain.WorkflowInstance, error)
	AvailableTransitions(ctx context.Context, req AvailableTransitionsRequest) (AvailableTransitionsResult, error)
	ExecuteTransition(ctx context.Context, req ExecuteTransitionRequest) (ExecuteTransitionResult, error)
	GetAuditTrail(ctx context.Context, tenantID, instanceID string) ([]domain.AuditEntry, error) // ErrNotFound if instance missing/invisible
}
```

WP0 stub in `engine.go`: `type Engine struct{...}`, `func New(store ports.WorkflowStore, eval rules.Evaluator, opts Options) *Engine`, every method returning `ErrNotImplemented`, and `var _ Service = (*Engine)(nil)`.

### 2.10 REST API contract (frozen)

**Common rules**
- Content type is `application/json`. Max body size is 1 MiB. Unknown JSON fields are ignored.
- Headers: `Authorization: Bearer <API_TOKEN>` is required only when `API_TOKEN` is set. `X-Tenant-ID` is optional unless `REQUIRE_TENANT=true`.
- Tenant visibility rule: a resource is visible iff `callerTenant == "" || resource.TenantID == callerTenant`. An invisible resource returns 404, never 403.
- List responses are always `{"items": [...]}` with a non-null array.
- Domain objects are serialized exactly with their Go JSON tags from §2.1.

**Error body (every non-2xx response)**
```json
{
  "error": {
    "code": "GUARD_FAILED",
    "message": "guard condition not satisfied",
    "details": [ { "path": "transitions[0].guard_expression", "code": "CEL_COMPILE_ERROR", "message": "...", "severity": "error" } ]
  }
}
```
`details` is present only for `INVALID_DEFINITION` (an array of `definition.Issue`) and for CEL compile errors (an array of `rules.Issue`).

**Error mapping.** Check the cases in this order; it is implemented in `internal/api/errors.go`.

| Condition | HTTP | code |
|---|---|---|
| bad JSON / `engine.ErrInvalidRequest` / missing tenant | 400 | `INVALID_REQUEST` |
| `definition.ErrInvalidDefinition` | 400 | `INVALID_DEFINITION` |
| `rules.ErrCompile` (on publish, outside the validator) | 400 | `INVALID_EXPRESSION` |
| missing or invalid bearer token | 401 | `UNAUTHORIZED` |
| `ports.ErrForbidden` | 403 | `FORBIDDEN` |
| `ports.ErrNotFound` | 404 | `NOT_FOUND` |
| `ports.ErrVersionConflict` (retries exhausted) | 409 | `VERSION_CONFLICT` |
| `ports.ErrAlreadyExists` | 409 | `ALREADY_EXISTS` |
| `rules.ErrEvaluation` | 422 | `GUARD_EVALUATION_ERROR` |
| `ports.ErrGuardFailed` | 422 | `GUARD_FAILED` |
| `ports.ErrDuplicateVote` | 422 | `DUPLICATE_VOTE` |
| `ports.ErrInvalidState` | 422 | `INVALID_STATE` |
| anything else | 500 | `INTERNAL` (the message is generic; the real error is logged) |

**Endpoints**

| Method & path | Request | Success |
|---|---|---|
| `GET /healthz` | – | 200 `{"status":"ok"}` |
| `GET /readyz` | – | 200 `{"status":"ok"}` / 503 `{"status":"unavailable"}` (store.Ping) |
| `POST /v1/workflows` | `WorkflowDefinition` (version/created_at ignored; `tenant_id` must be empty or equal to the header) | 201 stored `WorkflowDefinition` (version=1), `Location: /v1/workflows/{id}/versions/1`. 409 if workflow_id exists |
| `POST /v1/workflows/{workflow_id}/versions` | `WorkflowDefinition` (body `workflow_id` empty or equal to the path) | 201 stored def (version=N+1). 404 if no v1 |
| `GET /v1/workflows/{workflow_id}` | – | 200 latest `WorkflowDefinition` |
| `GET /v1/workflows/{workflow_id}/versions/{version}` | – | 200 `WorkflowDefinition` |
| `POST /v1/workflows/validate` | `WorkflowDefinition` | 200 `{"valid": bool, "issues": [Issue...]}` (always 200; never persists) |
| `POST /v1/cel/validate` | `{"expression": "doc.x == true"}` | 200 `{"valid": true, "issues": []}` or `{"valid": false, "issues": [{"message","line","column"}]}` |
| `POST /v1/instances` | `CreateInstanceRequest` | 201 `WorkflowInstance`, `Location: /v1/instances/{id}` |
| `GET /v1/instances?entity_type=&entity_id=` | both params required | 200 `{"items":[WorkflowInstance]}` |
| `GET /v1/instances/{instance_id}` | – | 200 `WorkflowInstance` (with votes) |
| `GET /v1/instances/{instance_id}/available-transitions?actor_id=u1&roles=a,b` | `roles` may be comma-separated and/or repeated; uses the stored context | 200 `AvailableTransitionsResult` |
| `POST /v1/instances/{instance_id}/available-transitions` | `{"actor":{"id","roles"},"entity_context":{...}}` | 200 `AvailableTransitionsResult` |
| `POST /v1/instances/{instance_id}/transitions/{transition_id}` | `ExecuteTransitionRequest` body | 200 `ExecuteTransitionResult` |
| `GET /v1/instances/{instance_id}/audit` | – | 200 `{"items":[AuditEntry]}` |

**Example: execute transition response**
```json
{
  "outcome": "VOTE_RECORDED",
  "instance": { "instance_id": "inst_0193...", "workflow_id": "wf_customs_clearance", "workflow_version": 1,
                "current_state": "pending_check", "status": "PENDING_APPROVAL", "version": 3, "state_seq": 1,
                "created_by": "usr_maker", "votes": [ { "vote_id": "vote_...", "round_key": "pending_check:tr_approve:1:1",
                "actor_id": "usr_982", "decision": "APPROVE", "...": "..." } ], "entity_context": { "...": "..." },
                "created_at": "...", "updated_at": "..." },
  "vote": { "vote_id": "vote_...", "...": "..." },
  "approval": { "round_key": "pending_check:tr_approve:1:1", "strategy": "QUORUM",
                "approve_count": 1, "required_approvals": 2, "remaining_approvals": 1 }
}
```

**Example: available transitions response**
```json
{
  "instance_id": "inst_...", "current_state": "pending_check", "status": "PENDING_APPROVAL", "version": 3,
  "items": [
    { "id": "tr_approve", "name": "Approve & Sign Off", "from": "pending_check", "to": "approved",
      "to_label": "Cleared for Submission", "requires_approval": true, "strategy": "QUORUM",
      "guard_passed": true, "allowed_decisions": ["APPROVE", "REJECT"],
      "approval": { "round_key": "pending_check:tr_approve:1:1", "strategy": "QUORUM",
                    "approve_count": 1, "required_approvals": 2, "remaining_approvals": 1 } }
  ]
}
```

**Webhook delivery (relay to host)**
- `POST {WEBHOOK_URL}` with the body = the `OutboxMessage.Payload` bytes exactly (an `EventPayload` JSON).
- Headers: `Content-Type: application/json`, `User-Agent: workflow-engine-relay/1`, `X-Event-ID: <message_id>`, `X-Event-Type: <event_type>`, `X-Signature-256: sha256=<hex(hmac_sha256(secret, body))>`.
- Success means a 2xx response. Delivery is at-least-once, so receivers must dedupe by `X-Event-ID`.
- Exported helpers in `internal/outbox/signature.go` (frozen signatures, implemented by WP6):
  ```go
  func Sign(secret, body []byte) string                 // "sha256=<hex>"
  func Verify(secret, body []byte, header string) bool  // constant-time (hmac.Equal)
  ```

### 2.11 TypeScript contract: `web/workflow-editor/src/types/workflow.ts`

```ts
export type StateType = 'INITIAL' | 'INTERMEDIATE' | 'FINAL';
export type ApprovalStrategy = 'ANY_ONE' | 'ALL' | 'QUORUM';
export type VoteDecision = 'APPROVE' | 'REJECT';

export interface StateSpec {
  id: string; label: string; type: StateType; category?: string;
  meta?: { position?: { x: number; y: number }; [k: string]: unknown };
}
export interface ApprovalConfig {
  required: boolean; strategy?: ApprovalStrategy; min_approvals?: number;
  prevent_self_approval?: boolean; eligible_count?: number; reject_state?: string;
}
export interface PostActionSpec { type: 'WEBHOOK' | 'EVENT' | string; target?: string; config?: Record<string, unknown>; }
export interface TransitionSpec {
  id: string; name: string; from: string; to: string; allowed_roles: string[];
  guard_expression?: string; approval_config: ApprovalConfig; post_actions?: PostActionSpec[];
}
export interface WorkflowDefinition {
  workflow_id: string; tenant_id?: string; version: number; name?: string; initial_state: string;
  states: StateSpec[]; transitions: TransitionSpec[]; created_at?: string;
}
export type Severity = 'error' | 'warning';
export interface DefinitionIssue { path: string; code: string; message: string; severity: Severity; }
export interface CelIssue { message: string; line?: number; column?: number; }
export interface CelValidationResult { valid: boolean; issues: CelIssue[]; }
export interface ApiErrorBody { error: { code: string; message: string; details?: unknown[] } }

// React Flow data payloads
export interface StateNodeData extends Record<string, unknown> { label: string; type: StateType; category?: string; meta?: StateSpec['meta']; }
export type TransitionEdgeData = Omit<TransitionSpec, 'id' | 'from' | 'to'> & Record<string, unknown>;
```

### 2.12 `examples/customs_clearance.json`

This is the spec's §4 JSON with three changes:
- `"name": "Customs Clearance"` is added.
- `"reject_state": "rejected"` is added inside `tr_approve.approval_config`, which makes the `rejected` FINAL state reachable.
- `"version"` is set to `1` (it is ignored on publish anyway).

---

## 3. Work Packages

### Dependency graph

```
WP0 ──► WP3 (storetest+memory) ──► WP4 (postgres), WP5 (mongo)
   ├──► WP1 (rules+definition)  ──► WP2 (engine; can start with fakes immediately)
   ├──► WP6 (outbox+api+cmd; uses fake engine.Service, memory store)
   ├──► WP7 (editor; independent, mocks API)
   └──► after WP1..WP6 merged: WP8 (e2e)
```

### WP0: Foundation (coordinator)
- **Owns:** go.mod, go.sum, Makefile, docker-compose.yml, .env.example, .gitignore, README skeleton, `examples/`, `internal/deps`, `internal/domain`, `internal/ports`, `internal/ids`, the frozen files and stubs listed in §2.5 and §2.7–2.9.
- **Tasks:**
  1. `go mod init github.com/faizulg/workflow-engine` and set the `go` directive.
  2. Write all frozen files from §2 plus the stubs.
  3. Add the dependencies (§1.2), then run `go mod tidy`.
  4. Write the compose file and the Makefile.
  5. Run `make up` and confirm both containers are healthy. Run the Mongo transaction smoke test: `docker compose exec mongo mongosh --quiet --eval 'db.hello().isWritablePrimary'` should print `true`.
  6. Write `.gitignore` covering `bin/`, `node_modules/`, `dist/`, `.env`, `coverage/`.
  7. Commit to `main` and create the worktrees.
- **Acceptance:** `go build ./... && go vet ./... && make lint` are green; `make up` exits 0; `make test` passes (no tests yet).

### WP1: Rules (CEL) + Definition validator
- **Owns:** `internal/rules/` (except `evaluator.go`), `internal/definition/` (except `issues.go`).
- **Depends on:** WP0.
- **Tasks: `rules/cel_evaluator.go`**
  - `NewCELEvaluator() (*CELEvaluator, error)` builds one shared `*cel.Env` with:
    - `cel.Variable("doc", cel.DynType)`, `invoice`, `actor` (dyn), and `cel.Variable("ctx", cel.MapType(cel.StringType, cel.DynType))`
    - `cel.CrossTypeNumericComparisons(true)`. This is required because JSON numbers arrive as `float64` and `invoice.amount <= 100000` compares a double with an int.
    - `ext.Strings()`
  - `Check`:
    - trim the expression; empty returns nil
    - `env.Compile`; convert issues to `[]Issue` with line and column from `issues.Errors()[i].Location`
    - reject if the output type is neither `bool` nor `dyn` (Issue message: `expression must evaluate to bool`).
  - `Evaluate`:
    - Use a cache `map[cacheKey]cel.Program` under `sync.RWMutex`, with `cacheKey{key.String(), expr}`.
    - Build programs with `env.Program(ast, cel.EvalOptions(cel.OptTrackState), cel.CostLimit(100_000), cel.InterruptCheckFrequency(100))`.
    - Build the activation:
      - `ctx` = the entity context (`{}` if nil)
      - `doc` and `invoice` = `EntityContext["doc"]` / `["invoice"]`, or `map[string]any{}` if absent
      - `actor` = `map[string]any{"id": ActorID, "roles": []any{...}}`. The actor binding always overrides any `actor` key in the context.
    - Run `prg.ContextEval(ctx, act)`.
    - A runtime error returns `fmt.Errorf("%w: %v", ErrEvaluation, err)`. A non-bool result returns an `ErrEvaluation` wrap.
- **Tasks: `definition/validator.go`**
  - `Validate(def, compiler) Result` runs `validateStates`, `validateTransitions`, `validateGuards`, `validateReachability` (warning) and returns every issue it finds, not only the first.
  - Rules:
    - non-empty `workflow_id`
    - all ids match `^[A-Za-z0-9_.\-]{1,128}$`
    - states non-empty; state ids unique; valid type
    - exactly one INITIAL state, and it equals `initial_state`
    - at least one FINAL state
    - transition ids unique; `from`/`to` exist
    - no transition from a FINAL state
    - `allowed_roles` non-empty
    - if `required`: strategy is "" or valid; QUORUM needs `min_approvals >= 1`; ALL needs `eligible_count >= 1`; a non-empty `reject_state` must exist
    - post_action `type` must be in {WEBHOOK, EVENT}
    - `guard_expression` compiles (CEL_COMPILE_ERROR, one Issue per transition, message joined)
    - warnings: unreachable states (BFS from the initial state over `to` plus `reject_state` edges), empty transition name, approval fields set while `required=false`.
  - `Normalize(def)` returns a copy with: required and empty strategy set to `ANY_ONE`; nil `States`/`Transitions`/`AllowedRoles` set to empty slices; trimmed guard expressions.
- **Tests (table-driven):**
  - customs example is valid with 0 errors
  - every error code has a negative case
  - CEL: `doc.has_invoice == true && doc.has_bol == true` is true/false per the context
  - `invoice.amount <= 100000` with `float64(45000)` is true
  - missing `invoice` with `|| doc.hs_verified == true` short-circuits to true
  - `has(doc.x)` works when `doc` is absent
  - `1 + 2` is a compile error (non-bool)
  - `undefined_var == 1` is a compile error
  - a runtime error (`ctx.a.b` on a missing key) wraps `ErrEvaluation`
  - the cache compiles once (instrument with a counter or test the internal map)
  - a concurrent Evaluate under `-race`
  - `actor.roles.exists(r, r == "x")` works.
- **Acceptance:** `go test -race ./internal/rules/... ./internal/definition/...` passes, with coverage of at least 85%.

### WP2: Engine
- **Owns:** `internal/engine/` (except `types.go`, `service.go`).
- **Depends on:** WP0. Use WP3 `memory` and WP1 `rules` once merged; before that, use in-package fakes (`fakeStore`, `fakeEvaluator` in `_test.go` files).
- **Tasks:**
  1. **`engine.go`**
     - `New` applies defaults.
     - `now()` = `Clock().UTC().Truncate(time.Millisecond)`.
     - The tenant check helper returns `ports.ErrNotFound` on mismatch.
  2. **`definitions.go`**
     - CreateWorkflow:
       - Normalize, then Validate; on failure return `result.Err()`.
       - Tenant: if body `tenant_id` is non-empty and differs from the caller's tenant (and the caller's tenant is non-empty), return ErrInvalidRequest. Otherwise set `def.TenantID = callerTenant` when it is non-empty.
       - If `GetLatestDefinition` succeeds, return `ErrAlreadyExists`.
       - Set version=1 and `CreatedAt=now`, then CreateDefinition.
     - PublishVersion:
       - Path and body id must agree.
       - Latest must exist (404) and be visible.
       - Set version = latest+1. On `ErrAlreadyExists`, retry up to 3 times, then return ErrAlreadyExists.
       - The tenant is inherited from latest.
     - GetDefinition: version 0 means latest; apply the tenant check.
     - `ValidateDefinition` = `definition.Validate(definition.Normalize(def), eval)`.
     - `ValidateExpression` = `eval.Check`.
  3. **`instances.go`**
     - CreateInstance:
       - Validate `workflow_id` and `created_by` (ErrInvalidRequest).
       - Load the definition (the pinned version or latest), with the tenant check.
       - Normalize the context (step 4).
       - Build the instance: `Version=1`, `StateSeq=0`, `Status=ACTIVE`, `CurrentState=def.InitialState`, `TenantID` = caller tenant or def tenant.
       - Audit: `CREATED`, to_state=initial, outcome `ACTIVE`, actor=created_by.
       - Outbox: one `workflow.instance.created` message.
       - Call `store.CreateInstance`.
     - Get, List, and Audit apply tenant filtering. List filters out invisible items.
  4. **`context_merge.go`**
     - `MergeContext(base, patch map[string]any) map[string]any` is a deep merge. Nested maps merge recursively; any other value, including arrays and nulls, replaces the old one; the request (patch) wins. It never mutates its inputs.
     - `NormalizeContext(m) (map[string]any, error)` does a JSON round-trip, so numbers become float64 and there are no typed structs. Apply it to every context before evaluating and persisting.
  5. **`executor.go`.** `ExecuteTransition` follows spec §7 / LLD exactly, with these decisions:
     - Validate the request: `actor.id` non-empty; decision ∈ {"", APPROVE, REJECT}.
     - Loop `attempt := 0..MaxRetries`:
       1. `GetInstance` plus the tenant check.
       2. `GetDefinition(inst.WorkflowID, inst.WorkflowVersion)`.
       3. If the status is terminal, return `ErrInvalidState`.
       4. Find the transition with `tr.ID == req.TransitionID && tr.From == inst.CurrentState`, else `ErrInvalidState`.
       5. RBAC: no intersection with `allowed_roles` returns `ErrForbidden`.
       6. If `PreventSelfApproval && actor.ID == inst.CreatedBy`, return `ErrForbidden`.
       7. If `!Required` and decision == REJECT, return `ErrInvalidRequest`.
       8. If `Required` and decision == "", treat it as APPROVE.
       9. Merge the context.
       10. Evaluate the guard, except for REJECT votes, which skip it (see A3). False returns `ErrGuardFailed`; an evaluator error is returned as-is.
       11. Build the commit (step 6).
       12. Call `CommitTransition`. On `ErrVersionConflict`, sleep with jittered backoff (respect ctx) and continue. Return any other result.
     - After the loop, return `ErrVersionConflict`.
  6. **Commit building (`payload.go`, `quorum.go`)**
     - **Non-approval transition**
       - `CurrentState=tr.To`.
       - `StateSeq++` (always, even on a self-loop).
       - Status: COMPLETED if the target is FINAL, else ACTIVE.
       - Audit `TRANSITIONED`.
       - Outbox: `workflow.transition.completed` plus post-action events (see A10).
     - **Approval transition**
       - `roundKey := domain.RoundKey(tr.From, tr.ID, inst.WorkflowVersion, inst.StateSeq)`.
       - If `inst.Votes` already has (roundKey, actor), return `ErrDuplicateVote`.
       - Build the vote with `vote_id=NewID("vote")`, roles = actor roles, `VotedAt=now`.
       - **REJECT:**
         - `CurrentState = RejectState` if set, else unchanged.
         - `StateSeq++` if the state changed.
         - `Status=REJECTED`.
         - Audit `REJECTED`.
         - Outbox `workflow.transition.rejected`.
         - Outcome `REJECTED`.
       - **APPROVE:**
         - `approveCount` = existing APPROVE votes in the round + 1.
         - If met, use the non-approval path above with outcome TRANSITIONED, and the audit details include the vote.
         - If not met: status `PENDING_APPROVAL`, state unchanged, audit `VOTE_RECORDED`, outbox `workflow.vote.recorded`.
     - Audit details: `{"decision","comment","vote_id","round_key","approve_count","required_approvals"}` where applicable.
     - The audit `Outcome` is the new status.
     - Every message gets:
       - `MessageID=NewID("msg")`
       - `Status=PENDING`
       - `NextRetryAt=now`
       - `MaxAttempts=OutboxMaxAttempts`
       - `CreatedAt=UpdatedAt=now`
       - `Payload` = the JSON-encoded `domain.EventPayload` with `EventID=MessageID` and `Instance.Version=ExpectedVersion+1`.
     - The persisted `EntityContext` is the merged one.
  7. **`available.go`.** AvailableTransitions:
     - Load the instance and definition, then merge the request context (not persisted).
     - If the status is terminal, return empty items.
     - For each transition with `tr.From == CurrentState`:
       1. Skip it if RBAC fails.
       2. Skip it if the self-approval rule fails.
       3. If Required and the actor already voted in the round, skip it.
       4. Evaluate the guard: `guardPassed` = (result true AND no error). Evaluation errors are logged at debug level and treated as false.
     - Non-approval transitions are listed iff `guardPassed`, with `allowed_decisions=[]`.
     - Approval transitions are always listed (after checks 1–3), with `allowed_decisions` = `[APPROVE]` if guardPassed, plus `REJECT`. `approval` progress is computed from the current round.
     - Fill `to_label` from the state label.
- **Tests (memory store plus the real CEL evaluator once merged):**
  - every branch above
  - the customs scenario end to end
  - QUORUM 2 needs two distinct approvers
  - ANY_ONE
  - ALL with eligible_count 3
  - ALL with 0 is never met
  - REJECT with and without reject_state
  - a REJECT vote succeeds even when the guard fails
  - a duplicate vote returns ErrDuplicateVote
  - self-approval returns Forbidden
  - wrong role returns Forbidden
  - wrong state returns InvalidState
  - terminal status returns InvalidState
  - a guard failure returns ErrGuardFailed
  - a guard runtime error wraps rules.ErrEvaluation
  - re-entering a state (loop `pending_check → draft → pending_check`) gives a fresh round: earlier approvers can vote again and old votes don't count
  - context deep merge is persisted
  - version pinning: an instance on v1 keeps v1 rules after v2 is published
  - retry: a store wrapper that injects N `ErrVersionConflict` gives success when N ≤ MaxRetries and 409 when it is exceeded
  - concurrency: 20 goroutines with distinct approvers on QUORUM 3 give exactly one TRANSITIONED, 2 VOTE_RECORDED, and the rest `ErrInvalidState`, with no other errors (set MaxRetries=50 in this test)
  - payload JSON shape matches `EventPayload`
  - post-action dedupe (A10)
  - tenant isolation returns NotFound.
- **Acceptance:** `go test -race ./internal/engine/...` passes, with coverage of at least 85%.

### WP3: Store contract suite + memory adapter (highest priority; merge first)
- **Owns:** `internal/storetest/`, `internal/adapters/memory/`.
- **Depends on:** WP0.
- **API:**
  ```go
  package storetest
  // Factory returns a FRESH, EMPTY, Init()-ed store; cleanup registered via t.Cleanup.
  type Factory func(t *testing.T) ports.Store
  func Run(t *testing.T, f Factory)            // runs both groups below as subtests
  func RunWorkflowStore(t *testing.T, f Factory)
  func RunOutboxStore(t *testing.T, f Factory)
  ```
  Fixtures are millisecond-truncated UTC times and helpers `NewDefinition(id, v)`, `NewInstance(def)`, `NewAudit`, `NewMessage(instanceID, nextRetryAt)`. Each subtest calls the factory itself, so every subtest is isolated.
- **Cases** (each is a named subtest; full list in §4).
- **Memory adapter:**
  - Uses a `sync.Mutex`.
  - Deep-copies on every read and write: JSON round-trip for maps, copies for slices.
  - Enforces the full contract: version check, unique votes, atomicity by validating everything before mutating, ClaimPending lease semantics, Mark* fencing on PROCESSING.
  - `Init`, `Ping`, and `Close` are no-ops.
- **Acceptance:** `go test -race ./internal/adapters/memory/ ./internal/storetest/` passes. `memory_test.go` calls `storetest.Run(t, func(t *testing.T) ports.Store { return memory.New() })`.

### WP4: PostgreSQL adapter
- **Owns:** `internal/adapters/postgres/`.
- **Depends on:** WP0. WP3 is needed only for the final test hookup; start immediately.
- **`migrations/0001_init.sql`:**
  ```sql
  CREATE TABLE IF NOT EXISTS workflow_definitions (
    workflow_id TEXT NOT NULL, version INT NOT NULL, tenant_id TEXT NOT NULL DEFAULT '',
    definition_json JSONB NOT NULL, created_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (workflow_id, version));
  CREATE TABLE IF NOT EXISTS workflow_instances (
    instance_id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL DEFAULT '', entity_type TEXT NOT NULL DEFAULT '',
    entity_id TEXT NOT NULL DEFAULT '', workflow_id TEXT NOT NULL, workflow_version INT NOT NULL,
    current_state TEXT NOT NULL, status TEXT NOT NULL, version BIGINT NOT NULL, state_seq BIGINT NOT NULL DEFAULT 0,
    created_by TEXT NOT NULL, entity_context JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMPTZ NOT NULL, updated_at TIMESTAMPTZ NOT NULL,
    FOREIGN KEY (workflow_id, workflow_version) REFERENCES workflow_definitions (workflow_id, version));
  CREATE INDEX IF NOT EXISTS idx_instances_entity ON workflow_instances (entity_type, entity_id, created_at);
  CREATE TABLE IF NOT EXISTS approval_votes (
    vote_id TEXT PRIMARY KEY, instance_id TEXT NOT NULL REFERENCES workflow_instances (instance_id),
    round_key TEXT NOT NULL, transition_id TEXT NOT NULL, from_state TEXT NOT NULL, actor_id TEXT NOT NULL,
    roles JSONB NOT NULL DEFAULT '[]'::jsonb, decision TEXT NOT NULL, comment TEXT NOT NULL DEFAULT '',
    voted_at TIMESTAMPTZ NOT NULL,
    CONSTRAINT uq_votes_round_actor UNIQUE (instance_id, round_key, actor_id));
  CREATE TABLE IF NOT EXISTS audit_logs (
    event_id TEXT PRIMARY KEY, instance_id TEXT NOT NULL, payload_json JSONB NOT NULL,
    occurred_at TIMESTAMPTZ NOT NULL);
  CREATE INDEX IF NOT EXISTS idx_audit_instance ON audit_logs (instance_id, occurred_at, event_id);
  CREATE TABLE IF NOT EXISTS outbox_events (
    message_id TEXT PRIMARY KEY, instance_id TEXT NOT NULL, event_type TEXT NOT NULL, payload JSONB NOT NULL,
    status TEXT NOT NULL, attempts INT NOT NULL DEFAULT 0, max_attempts INT NOT NULL,
    next_retry_at TIMESTAMPTZ NOT NULL, locked_until TIMESTAMPTZ NULL, last_error TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL, updated_at TIMESTAMPTZ NOT NULL);
  CREATE INDEX IF NOT EXISTS idx_outbox_pending ON outbox_events (status, next_retry_at);
  CREATE INDEX IF NOT EXISTS idx_outbox_locked ON outbox_events (status, locked_until);
  ```
- **Tasks:**
  - **`Open` and connection setup.** `Open` uses `pgxpool.ParseConfig`. If `Schema` is set, add `cfg.ConnConfig.RuntimeParams["search_path"] = schema`.
  - **`Init`** runs:
    - `CREATE SCHEMA IF NOT EXISTS` (via a pool without search_path, or `quote_ident`)
    - `pg_advisory_lock(hashtext(schema))`
    - the `schema_migrations(version TEXT PK, applied_at)` table
    - each embedded `migrations/*.sql` file in lexical order, inside a transaction.
  - **CommitTransition** follows spec §6/LLD:
    - Run `UPDATE ... WHERE instance_id=$ AND version=$ RETURNING ...`.
    - If 0 rows, `SELECT 1` decides between `ErrNotFound` and `ErrVersionConflict`.
    - Insert the vote. On 23505 with `ConstraintName=="uq_votes_round_actor"`, return `ErrDuplicateVote`; any other 23505 returns `ErrAlreadyExists`.
    - Insert the audit row, using the full `AuditEntry` JSON in `payload_json`.
    - Insert the outbox rows (batch).
    - Select the votes, then commit. Use `defer tx.Rollback`.
  - **CreateInstance error mapping:** 23505 returns `ErrAlreadyExists`; 23503 (FK) returns `ErrNotFound`.
  - **Store `definition_json`** as the full definition JSON.
  - **ClaimPending:**
    ```sql
    WITH due AS (SELECT message_id FROM outbox_events
      WHERE (status='PENDING' AND next_retry_at <= $1) OR (status='PROCESSING' AND locked_until <= $1)
      ORDER BY next_retry_at, message_id FOR UPDATE SKIP LOCKED LIMIT $2)
    UPDATE outbox_events o SET status='PROCESSING', locked_until=$3, updated_at=$1
    FROM due WHERE o.message_id = due.message_id RETURNING o.*
    ```
    Sort the result in Go by (next_retry_at, message_id).
  - **Mark\*:** `... WHERE message_id=$1 AND status='PROCESSING'`. If 0 rows, return `ErrNotFound`.
  - **Payload:** written as `string(payload)` with `::jsonb`. Read it back as `[]byte`. JSONB reorders keys, so equality is semantic; this is fine because the relay signs the bytes it actually sends.
  - **Read conversions:**
    - `pgx.ErrNoRows` becomes `ErrNotFound`.
    - Times are converted `.UTC()`.
    - `entity_context` is decoded into `map[string]any`; `nil` becomes an empty map for reads (empty map ⇔ omitted).
- **Integration test:** `store_integration_test.go` reads `TEST_POSTGRES_DSN`. The factory:
  - creates schema `t_<random hex>`
  - calls `Open` with Schema and `Init`
  - in cleanup, runs `DROP SCHEMA ... CASCADE` and Close
  - calls `storetest.Run`.
- **Acceptance:** `make test-pg` is green; running it twice in a row is still green (idempotent Init).

### WP5: MongoDB adapter
- **Owns:** `internal/adapters/mongodb/`.
- **Depends on:** WP0 (WP3 for the hookup).
- **Collections and indexes (`EnsureIndexes`, called from `Init`; creating indexes also creates the collections, which must happen before any transaction):**
  - `workflow_definitions`: `_id: "<workflow_id>:<version>"` plus a unique index `{workflow_id:1, version:1}`.
  - `workflow_instances`: `_id: instance_id`, index `{entity_type:1, entity_id:1, created_at:1}`.
  - `approval_votes`: `_id: vote_id`, unique index `{instance_id:1, round_key:1, actor_id:1}`, and index `{instance_id:1, voted_at:1}`. This uses a separate collection rather than an embedded array, for unique-index parity with Postgres.
  - `audit_logs`: `_id: event_id`, index `{instance_id:1, occurred_at:1, _id:1}`.
  - `outbox_events`: `_id: message_id`, indexes `{status:1, next_retry_at:1}` and `{status:1, locked_until:1}`.
- **Tasks:**
  - **`docs.go`:** private bson-tagged mirror structs plus mappers. There are no bson tags on domain types.
  - **Client options:** set BSON options so nested documents decode as maps (`DefaultDocumentM` or its v2 equivalent; check the v2 docs).
  - **`normalize.go`:** ALSO implement `normalize(any) any`, which recursively converts `bson.D`/`bson.M`/`bson.A`/`primitive` types into `map[string]any`/`[]any`, and `int32`/`int64` into `float64` inside context/meta/config/details. The contract test checks deep equality after the JSON round-trip.
  - **Payload** is stored as a string field (exact bytes are kept).
  - **Transactions:** use manual sessions, not `WithTransaction`, so that conflicts surface to the engine's bounded retry loop instead of the driver's 120 s internal retry:
    ```
    sess := client.StartSession(); defer sess.EndSession(ctx)
    sess.StartTransaction(options.Transaction().SetReadConcern(snapshot).SetWriteConcern(majority))
    sctx := mongo.NewSessionContext(ctx, sess)  // v2 API; verify name
    ... ops with sctx ...; on error sess.AbortTransaction(ctx); else sess.CommitTransaction(sctx)
    ```
  - **CommitTransition:**
    1. Run `FindOneAndUpdate({_id, version: expected}, {$set: {current_state, status, state_seq, entity_context, updated_at}, $inc: {version: 1}})` with `ReturnDocument(After)`.
    2. On `ErrNoDocuments`, a `CountDocuments({_id})` returns NotFound or VersionConflict.
    3. Insert the vote; a duplicate key on the round index returns `ErrDuplicateVote`.
    4. Insert the audit entry and `InsertMany` the outbox messages.
    5. Find the votes and commit.
    6. Map errors anywhere in the transaction: a `WriteConflict` (code 112) or an error labelled `TransientTransactionError` returns `ports.ErrVersionConflict`. A commit result that is `UnknownTransactionCommitResult` is retried by committing once more.
  - **CreateInstance:** in a transaction, check the definition exists (NotFound), insert the instance (a dup becomes `ErrAlreadyExists`), the audit entry, and the outbox messages.
  - **ClaimPending:** a loop of up to `batchSize` calls of `FindOneAndUpdate(filter $or..., $set {status:PROCESSING, locked_until: now+lease, updated_at: now}, sort {next_retry_at:1, _id:1}, ReturnDocument After)`. Stop at `ErrNoDocuments`. Run it outside transactions.
  - **Mark\*:** `UpdateOne({_id, status: "PROCESSING"}, ...)`. If `MatchedCount==0`, return `ErrNotFound`.
  - **Times:** convert to UTC on read.
- **Integration test:** reads `TEST_MONGO_URI`. The factory uses database `wf_test_<random hex>`, calls Init, and in cleanup drops the database and closes the client.
- **Acceptance:** `make test-mongo` is green, including the concurrency cases.

### WP6: Outbox relay + HTTP API + config + cmd/server + Dockerfile
- **Owns:** `internal/outbox/`, `internal/api/`, `internal/config/`, `cmd/server/`, `Dockerfile`, and the `server` block in docker-compose (coordinate the edit with WP0; it is the only shared file and is touched once).
- **Depends on:** WP0. Use WP3 memory for relay tests after it merges; the API tests use a hand-written fake `engine.Service`.
- **Outbox tasks:**
  - `signature.go`: Sign/Verify exactly as in §2.10.
  - `sender.go`:
    - `type Sender interface{ Send(ctx context.Context, msg domain.OutboxMessage) error }`
    - `WebhookSender{URL string; Secret []byte; Client *http.Client}` sets the §2.10 headers and treats any non-2xx as an error (it reads at most 4 KiB of the body into the error).
  - `backoff.go`: `Backoff(attempt int, base, max time.Duration, rnd func() float64) time.Duration` = `min(base*2^(attempt-1) + jitter[0,base), max)`.
  - `relay.go`:
    - `type Config{PollInterval, LeaseDuration, BatchSize, Concurrency, BackoffBase, BackoffMax}`
    - `NewRelay(store ports.OutboxStore, sender Sender, cfg Config, clock func() time.Time, log *slog.Logger) *Relay`
    - `ProcessOnce(ctx) (int, error)`:
      - claim a batch, then send in parallel with a semaphore sized `Concurrency`
      - each send uses a per-message ctx timeout
      - on success, `MarkSent`
      - on failure, with `n := msg.Attempts+1`: if `n >= msg.MaxAttempts`, `MarkFailed`; else `MarkRetry(now+Backoff(n))`
      - an `ErrNotFound` from Mark* is logged and ignored (the lease was lost).
    - `Run(ctx) error` loops on a ticker until ctx is done, and calls ProcessOnce immediately again when the batch came back full.
- **API tasks:**
  - `api.NewServer(svc engine.Service, opts Options) http.Handler` with `Options{APIToken string; RequireTenant bool; CORSAllowedOrigins []string; Ready func(context.Context) error; Logger *slog.Logger; MaxBodyBytes int64}`.
  - Middleware order:
    1. recover (500)
    2. request log (method, path, status, duration)
    3. CORS, including the OPTIONS preflight and allowing headers `Authorization, Content-Type, X-Tenant-ID`
    4. auth (only on `/v1/`)
    5. tenant extraction into the context
    6. `http.MaxBytesReader`
  - Handlers per §2.10. `writeError` follows the mapping table; `writeJSON` sets the status. Path values come from `r.PathValue`.
- **Config:** `config.Load() (Config, error)` parses the env from §1.5 and validates it (an unknown driver, a missing secret when a URL is set, or lease ≤ timeout is an error).
- **cmd/server:**
  1. load config and set up slog
  2. open the store by driver (`memory.New()` / `postgres.Open` / `mongodb.Open`); if AUTO_MIGRATE, call `Init`
  3. `rules.NewCELEvaluator()`, then `engine.New`, then `api.NewServer`
  4. start the relay goroutine if `WEBHOOK_URL` is set
  5. `signal.NotifyContext` handles SIGINT/SIGTERM: `srv.Shutdown(10s)`, then stop the relay, then `store.Close`.
- **Dockerfile:** multi-stage. Build stage `golang:<ver>-alpine`, `CGO_ENABLED=0 go build -o /server ./cmd/server`. Runtime stage `gcr.io/distroless/static:nonroot`, exposing 8080.
- **Tests:**
  - `httptest` for every endpoint and every error-mapping row
  - auth on/off
  - REQUIRE_TENANT
  - CORS preflight
  - roles query parsing (`roles=a,b&roles=c` gives [a b c])
  - Sign/Verify vectors
  - backoff bounds
  - relay against memory store + `httptest.Server`: success becomes SENT; 500 becomes PENDING with attempts 1 and next_retry in the future; reaching max attempts gives FAILED; the receiver sees a valid signature and the header IDs
  - lease expiry redelivers.
- **Acceptance:**
  - `go test -race ./internal/outbox/... ./internal/api/... ./internal/config/...` passes.
  - After WP1–WP3 merge: `DB_DRIVER=memory go run ./cmd/server` plus the curl smoke flow (publish the customs example, create an instance, run available-transitions, execute) works.
  - `docker build .` succeeds.

### WP7: React Flow editor
- **Owns:** `web/workflow-editor/`.
- **Depends on:** WP0 contracts only. Mock the API in tests.
- **Stack:**
  - runtime: Vite (latest), React 18.3, TypeScript (strict), `@xyflow/react` v12
  - dev: vitest, jsdom, @testing-library/react, @testing-library/jest-dom
  - no state-management library: use React Flow's `useNodesState`/`useEdgesState` plus local state
  - no layout library: write your own `layout.ts`.
- **CEL check decision (recommended):** the backend endpoint `POST /v1/cel/validate` is the authoritative check. It uses the same cel-go environment as runtime and publish, so there is no parser drift.
  - `useCelValidation(expr)`: debounce 400 ms, AbortController, an LRU cache of results; status `idle | checking | valid | invalid | unavailable`.
  - A tiny client-side heuristic runs instantly and offline: balanced `()[]{}`, closed quotes, no trailing operator. It is shown as a warning only. When the backend is unavailable, show "server validation unavailable" and fall back to the heuristic.
  - The validator is injectable through the `celValidator` prop, so hosts can supply their own.
- **Components:**
  - `WorkflowEditor` props:
    ```ts
    { definition?: WorkflowDefinition; onChange?: (def, issues: DefinitionIssue[]) => void;
      onPublish?: (def) => Promise<void> | void; apiBaseUrl?: string /* default '' */;
      celValidator?: (expr) => Promise<CelValidationResult>; readOnly?: boolean; height?: number | string }
    ```
    It wraps itself in `<ReactFlowProvider>` and imports `@xyflow/react/dist/style.css`.
  - `StateNode` (`React.memo`): label, a type badge coloured by type, category, target/source `Handle`s. An INITIAL node has no target handle restriction (loops are allowed). A FINAL node has no source handle.
  - `TransitionEdge` (`React.memo`, `BaseEdge` + `EdgeLabelRenderer`): shows the name plus small badges ("approval: QUORUM 2", "guard"). It offsets parallel edges between the same pair of nodes and draws self-loops as an arc.
  - `StateDrawer` (fields id, label, type, category). Renaming an id rewrites `source`/`target` on connected edges and `initial_state`.
  - `TransitionDrawer` mapping 1:1 to `TransitionSpec` (from §9 of the spec): name, `RolesInput` (tag input), `GuardExpressionInput` (monospace textarea plus validation status and line/col messages), the approval `required` toggle and strategy select, `min_approvals` (QUORUM), `eligible_count` (ALL), `prevent_self_approval`, a `reject_state` select, and `PostActionsEditor` (type select, target, config as a JSON textarea).
  - `Toolbar`: Add State, Auto-layout, Import JSON (file/paste), Export JSON (download), Validate (calls `POST /v1/workflows/validate`), Publish.
  - `IssuesPanel`: lists client and server issues; clicking one selects the node or edge.
- **Serializer (`serializer.ts`):**
  - `definitionToGraph(def)`: node id = `state.id`, position = `meta.position` or `layout.ts` (BFS layering from the initial state: column = depth × 260, row × 140), `type: 'state'`; edge id = `tr.id`, source/target = from/to, `type: 'transition'`, data = the transition minus id/from/to.
  - `graphToDefinition(nodes, edges, base: Pick<WorkflowDefinition,'workflow_id'|'name'|'tenant_id'|'version'|'initial_state'>)`: writes the position into `meta.position` (rounded) and keeps other meta keys.
  - On connect, a new transition gets: id `tr_<source>_<target>` (suffixed `_2`, `_3`… if taken), name `"<Source label> → <Target label>"`, `allowed_roles: []`, `approval_config: {required:false}`.
  - `graphChecks.ts` mirrors the structural rules of the Go validator with the same issue codes (everything except CEL).
- **Demo `App.tsx`:**
  - Loads `fixtures/customs_clearance.json`.
  - Has a Workflow-ID input with "Load from server" (`GET /v1/workflows/{id}`).
  - Publish tries `POST /v1/workflows/{id}/versions` and, on 404, falls back to `POST /v1/workflows`, then shows the returned version.
  - Vite dev proxy: `/v1 → http://localhost:8080`.
- **Library build:** `vite.config.ts` with a `lib` mode (entry `src/index.ts`, React as an external), behind the script `build:lib`.
- **Scripts:** `dev`, `build` (`tsc -b && vite build`), `build:lib`, `test` (`vitest run`), `typecheck` (`tsc --noEmit`), `preview`.
- **Tests:**
  - the serializer round-trip of the customs fixture equals the original (ignoring added `meta.position`)
  - positions are kept
  - id rename propagates
  - graphChecks for each code
  - the CEL heuristic
  - the `useCelValidation` debounce/abort with fake timers and a mocked fetch
  - render smoke tests: `WorkflowEditor` renders 4 nodes; clicking an edge opens `TransitionDrawer` with the fields filled in. `test/setup.ts` must mock `ResizeObserver` and `DOMMatrixReadOnly` for jsdom.
- **Acceptance:** `npm run typecheck && npm test && npm run build` pass. Manually: with the backend running on memory, `npm run dev` lets you edit the guard and shows a live error for `doc.has_invoice ==`, and Publish returns a version.

### WP8: End-to-end verification, webhook receiver, README
- **Owns:** `test/e2e/`, `cmd/webhook-receiver/`, and the final README.md.
- **Depends on:** WP1–WP6 merged; WP7 for the README section only.
- **`cmd/webhook-receiver`:**
  - Flags/env: `ADDR=:9090`, `WEBHOOK_SECRET`, `FAIL_FIRST_N=0`.
  - Verifies `X-Signature-256` with `outbox.Verify` and returns 401 if it is invalid.
  - Dedupes by `X-Event-ID` (in memory) and logs `event_type`, instance, and state.
- **e2e harness (`//go:build e2e`):**
  - `TestMain` builds `./cmd/server` into a temp dir.
  - For each driver in `E2E_DRIVERS`:
    - Start an in-process receiver (`httptest.Server` that records verified deliveries, counts invalid signatures, and can fail the first delivery of chosen event ids with 500).
    - Launch the server subprocess on a free port with: `DB_DRIVER`, the DSN, `POSTGRES_SCHEMA=e2e_<rand>` / `MONGO_DATABASE=wf_e2e_<rand>`, `WEBHOOK_URL=<receiver>`, `WEBHOOK_SECRET`, `OUTBOX_POLL_INTERVAL=100ms`, `OUTBOX_BACKOFF_BASE=200ms`, `ENGINE_MAX_RETRIES=20`.
    - Wait for `/readyz`. Clean up the process and the schema/database afterwards.
- **Scenarios** (subtests per driver; identical assertions for both DBs):
  1. Publish the customs workflow (201, v1). Publish again to `/versions` (v2, with a stricter guard). GET latest is 2. A duplicate POST `/v1/workflows` gives 409. An invalid definition (dangling `to`, bad CEL) gives 400 `INVALID_DEFINITION` with details.
  2. `POST /v1/cel/validate`: a valid and an invalid expression.
  3. Create an instance pinned to `workflow_version: 1` (created_by `usr_maker`, context `has_invoice:false`). Available transitions for the maker are empty. Execute `tr_submit_review` gives 422 `GUARD_FAILED`.
  4. Execute with context `{doc:{has_invoice:true,has_bol:true}}` gives TRANSITIONED, state `pending_check`, `state_seq` 1.
  5. Approvals on `tr_approve`:
     - the maker (who also has the checker role) gets 403
     - `usr_ops` with a wrong role gets 403
     - `checker_1` APPROVE gives VOTE_RECORDED, remaining 1
     - `checker_1` again gives 422 `DUPLICATE_VOTE`
     - available-transitions for `checker_1` excludes `tr_approve`; for `checker_2` it includes it with `allowed_decisions` [APPROVE, REJECT]
     - `checker_2` APPROVE gives TRANSITIONED, status COMPLETED
     - any further execution gives 422 `INVALID_STATE`.
  6. Reject path: a new instance, submit, then `checker_1` REJECT gives status REJECTED, state `rejected`.
  7. Version pinning: an instance on v1 is evaluated with v1's guard even though v2 is the latest.
  8. Concurrency: a new instance at `pending_check` and 8 concurrent distinct approvers on QUORUM 2. There are no 5xx responses; exactly 1 TRANSITIONED; exactly 1 VOTE_RECORDED; all the rest are 422 `INVALID_STATE` (409s are tolerated and counted, but must be ≤ 1); the final instance has exactly 2 votes in the round.
  9. Audit: `GET /audit` is ordered and the actions match the sequence (CREATED, TRANSITIONED, VOTE_RECORDED, …).
  10. Webhooks:
      - within 15 s the receiver has every expected `(event_type, instance_id)` pair
      - 0 invalid signatures
      - every body's `event_id == X-Event-ID`
      - the payload decodes into `domain.EventPayload`
      - Retry: an event id that was failed once is delivered again with the same `X-Event-ID`.
  11. Tenant isolation: create with `X-Tenant-ID: a`; GET with `X-Tenant-ID: b` gives 404.
  12. Entity lookup: `GET /v1/instances?entity_type=&entity_id=` returns the instance.
- **README:** quickstart (`make up`, `make run-pg`, `make receiver`, `make web-dev`), a curl walkthrough of the customs flow, config reference, architecture, and the assumptions (§5).
- **Acceptance:** `make e2e` is green for both drivers twice in a row; `make ci` is green.

---

## 4. Shared Contract Test Suite (`internal/storetest`)

There is one suite. The memory, Postgres, and Mongo adapters each run it through `storetest.Run(t, factory)`, so all three are verified against identical behaviour. Every subtest gets a fresh store from the factory: a Postgres schema per subtest, a Mongo database per subtest, or a new memory store. All times in fixtures are UTC and truncated to milliseconds. Payloads are compared semantically (JSON unmarshal, then deep equal); contexts and meta are compared after a JSON round-trip.

**Definitions**
- `Definition/RoundTrip`: nested `meta`, `post_actions.config`, all `approval_config` fields including `reject_state`, and `created_at` survive.
- `Definition/DuplicateVersion` returns `ErrAlreadyExists`.
- `Definition/NotFound`: Get and GetLatest on an unknown id return `ErrNotFound`.
- `Definition/LatestIsMaxVersion`: insert v1, v3, v2; latest is v3.
- `Definition/ConcurrentSameVersion`: 10 goroutines give exactly 1 nil and 9 `ErrAlreadyExists`.

**Instances**
- `Instance/RoundTrip`: the context has nested maps, arrays, float64, bool, string, and null; all fields equal; votes are empty.
- `Instance/CreateIsAtomic`: the audit trail has 1 entry; `GetOutboxMessage` finds the message with status PENDING.
- `Instance/Duplicate` returns `ErrAlreadyExists`, and the second call's audit/outbox are NOT persisted.
- `Instance/UnknownDefinition` returns `ErrNotFound`.
- `Instance/GetNotFound`.
- `Instance/ListByEntity`: filters correctly, is ordered by created_at, returns an empty non-error result for no match.

**CommitTransition**
- `Commit/AdvancesVersion`: the returned version = expected+1; mutable fields are updated; immutable fields (created_by, workflow_id, created_at, tenant, entity) are unchanged even if `cmd.Instance` differs; the result equals `GetInstance`.
- `Commit/WithVote`: the vote is persisted with every field; votes are ordered.
- `Commit/StaleVersion` returns `ErrVersionConflict`, and the vote, audit, outbox, and version are all unchanged.
- `Commit/DuplicateVote`: the same (round, actor) at the correct version returns `ErrDuplicateVote`, and nothing is persisted (version unchanged, audit count unchanged, outbox message absent).
- `Commit/SameActorDifferentRound` is OK.
- `Commit/MissingInstance` returns `ErrNotFound`.
- `Commit/MultipleOutboxMessages`: all are persisted.
- `Commit/ConcurrentSameExpectedVersion`: 20 goroutines give exactly 1 success and 19 `ErrVersionConflict`; the audit count is 2.
- `Commit/ConcurrentRetryLoop`: 10 distinct actors each run read, then commit-with-vote, then retry on conflict; the final version is 11, there are 10 votes, and 11 audit entries.
- `Audit/Ordering` follows commit order with ties broken by event_id; `Audit/UnknownInstance` returns empty with no error.

**Outbox**
- `Outbox/ClaimDueOnly`: a future `next_retry_at` is not claimed.
- `Outbox/ClaimSetsLease`: status PROCESSING, `locked_until = now+lease`; a second claim at the same `now` returns nothing.
- `Outbox/LeaseExpiryReclaims`: a claim at `now+lease+1ms` returns the message again.
- `Outbox/BatchSizeAndOrder`: the batch is limited to N and ordered by `next_retry_at`.
- `Outbox/ConcurrentClaimersNoDuplicates`: 50 messages, 8 goroutines claiming batches of 5 in a loop; the union is exactly 50 with no message claimed twice. This is the SKIP LOCKED / atomic FindOneAndUpdate guarantee.
- `Outbox/MarkSent`: SENT, attempts+1, `locked_until` nil, never claimed again.
- `Outbox/MarkRetry`: PENDING, attempts+1, `last_error`; not claimable before `nextRetryAt`, claimable after it.
- `Outbox/MarkFailed`: FAILED and never claimed.
- `Outbox/MarkRequiresProcessing`: Mark* on a PENDING or unknown message returns `ErrNotFound`.
- `Outbox/PayloadAndFields`: payload JSON, `max_attempts`, and `instance_id` round-trip.

---

## 5. Ambiguities and Recommended Assumptions

| # | Ambiguity | Decision |
|---|---|---|
| A1 | **Reject target state.** The spec says "REJECTED (or configured reject target state)", but there is no config field, and the example's `rejected` state is unreachable. | Additive `approval_config.reject_state`. A REJECT vote sets `status=REJECTED` (terminal). `current_state` becomes `reject_state` if set, else stays at `from`. The validator checks that `reject_state` exists. |
| A2 | Does one REJECT end the round under QUORUM or ALL? | Yes. A single REJECT immediately rejects the instance, per the spec. |
| A3 | Is the guard evaluated for REJECT votes? | No. A REJECT skips the guard, because a checker must be able to reject exactly when conditions are not met. RBAC, self-approval, and duplicate-vote checks still apply. APPROVE and non-approval transitions require the guard. Available-transitions exposes this through `guard_passed` and `allowed_decisions`. |
| A4 | ALL without `eligible_count` | The validator errors (`ALL_ELIGIBLE_COUNT`). At runtime, `eligible_count=0` means the quorum is never met (spec semantics). |
| A5 | **Vote round reset when re-entering a state.** The spec's key `<from>:<tr>:<version>` would block re-votes and count stale approvals after a send-back loop. | Additive `WorkflowInstance.StateSeq`, incremented on every state change. Round key = `<from>:<tr_id>:<wf_version>:<state_seq>`. Votes from older rounds stay in the history but never count. |
| A6 | Decision on non-approval transitions | `""`/APPROVE is ignored; REJECT returns 400 `INVALID_REQUEST`. On approval transitions an empty decision defaults to APPROVE. Any other value returns 400. |
| A7 | Required approval with an empty strategy | Normalized to `ANY_ONE` at publish time. |
| A8 | Scope of `prevent_self_approval` | Applies whenever the flag is set, to any decision and to non-approval transitions too. It compares only against `created_by` (prior votes are not checked). |
| A9 | Instance status after a non-approval transition taken while PENDING_APPROVAL on another transition | The normal rule: ACTIVE, or COMPLETED if the target is FINAL. The open round is abandoned, because `state_seq` changes. |
| A10 | **How the post_actions WEBHOOK target maps to a URL** | Targets are logical event types, not URLs, which avoids SSRF and secrets in definitions. There is one destination, `WEBHOOK_URL`, configured at the server. The engine always emits the lifecycle event the spec mandates. When a transition actually completes (TRANSITIONED only), each `post_action` whose `target` (default `workflow.transition.completed`) differs from the lifecycle type and from earlier ones adds one more outbox message with `event_type=target` and `payload.post_action` set. The customs example therefore produces exactly one message per completed transition. `EVENT` is handled identically. Per-target URL routing is a future extension (a config map). |
| A11 | Tenant scoping and auth | Optional static bearer token (`API_TOKEN`), optional `X-Tenant-ID` (mandatory with `REQUIRE_TENANT`). Visibility: an empty caller tenant sees everything (single-tenant mode); otherwise the tenant must match, and a mismatch returns 404. `workflow_id` is globally unique, not per tenant. Real authn (JWT/mTLS) belongs to the host or gateway. |
| A12 | Available-transitions semantics | Excludes: terminal instances, transitions not from the current state, RBAC failures, self-approval failures, actors who already voted in the current round, and non-approval transitions whose guard is false. Guard runtime errors are treated as false, not as an HTTP error. `entity_context` in the POST body is merged for evaluation only. The GET variant uses the stored context. |
| A13 | ID generation | Server-generated, prefixed UUIDv7: `inst_`, `vote_`, `evt_`, `msg_`. They are time-ordered, which makes them good tiebreakers. Clients cannot supply instance IDs. |
| A14 | `entity_context` merge | Deep merge: maps merge recursively; arrays, scalars, and null replace; the request wins. The merged context is JSON-normalized (numbers become float64) and persisted on every commit, including vote-only commits. |
| A15 | CEL variables | `doc`, `invoice`, `actor` (dyn) and `ctx` (the whole context map). Other top-level keys are reached through `ctx.<key>`. Absent `doc`/`invoice` are bound to `{}` so `has()` works. `actor = {id, roles}` always overrides. Cross-type numeric comparisons are enabled. |
| A16 | Outbox payload shape | `domain.EventPayload` (§2.2), with `event_id == message_id == X-Event-ID`. The signature covers the exact bytes sent. Postgres JSONB may reorder keys, which is harmless. |
| A17 | Outbox attempts and fencing | Every Mark* increments `attempts`. The relay computes `n = attempts+1`; if `n >= max_attempts` it calls FAILED. Mark* only applies to PROCESSING rows. Delivery is at-least-once (lease expiry can cause duplicates), and receivers dedupe. Every non-2xx response, including 4xx, is retried (spec). |
| A18 | Relay with no URL | Not started; messages stay PENDING and are delivered once a URL is configured. |
| A19 | Version numbering | Server-assigned: create gives 1, `/versions` gives latest+1. The body's `version`/`created_at` are ignored. Concurrent publishes are resolved by the unique key plus up to 3 retries. |
| A20 | Instance `version` start value | 1 on create, +1 per commit. `state_seq` starts at 0. |
| A21 | Timestamp precision | Milliseconds, UTC (Mongo limit), applied engine-wide. |
| A22 | Unknown transition id vs. a transition not from the current state | Both return `ErrInvalidState` (422), per the spec LLD. |
| A23 | Additional validator rules not in the spec | Exactly one INITIAL state; no outgoing transitions from FINAL states; unique transition ids; id charset. Unreachable states and empty names are warnings only. |
| A24 | Extra endpoints not in the spec | Added: `GET` definition by latest and by version (needed by the editor), `POST /v1/workflows/validate`, `POST /v1/cel/validate`, `GET /v1/instances?entity_type&entity_id`, `GET /v1/instances/{id}`, `/healthz`, `/readyz`. gRPC, list/delete workflows, and pagination are out of scope. |
| A25 | Mongo votes: embedded array or separate collection | Separate `approval_votes` collection with a unique index, for parity with Postgres. `GetInstance` assembles the votes. |

---

## 6. Risks and Mitigations

| Risk | Mitigation |
|---|---|
| Mongo replica-set init or host naming breaks connections | Healthcheck-driven `rs.initiate`, `directConnection=true` everywhere, `--wait` in `make up`. |
| Mongo `WithTransaction` silently retries write conflicts for up to 120 s; WriteConflict errors | Manual session transactions. Map code 112 / `TransientTransactionError` to `ErrVersionConflict` and let the engine's bounded loop retry. |
| Collections created implicitly inside transactions fail or deadlock | `Init` creates all collections and indexes up front; every factory and the server call `Init`. |
| BSON decoding yields `bson.D`, int32, or local times, breaking deep-equal and CEL | `normalize.go`, the DefaultDocumentM-style client option, UTC conversion, and contract round-trip tests. |
| CEL double-vs-int comparisons fail (`invoice.amount <= 100000`) | `cel.CrossTypeNumericComparisons(true)` plus an explicit unit test. |
| cel-go or mongo v2 API names differ from memory (e.g. session context helpers) | Agents check `go doc` against the module version that WP0 pinned. Every API assumption in this plan is marked "verify". |
| JSONB reformats payloads, breaking HMAC | Sign the bytes actually sent; the receiver verifies the raw body. |
| Parallel test packages share a DB, so outbox claims steal each other's rows | Schema per subtest (Postgres) or database per subtest (Mongo); e2e uses its own schema/database. |
| Agents break each other's builds or edit go.mod concurrently | Worktrees per WP, frozen go.mod via `deps.go`, coordinator-only merges, and compiling stubs from WP0. |
| `-race` needs cgo/gcc, which may be missing on the box | `RACE ?= -race` overridable; `sudo apt-get install -y build-essential` recommended in WP0. |
| Retry exhaustion under heavy contention gives 409 | `ENGINE_MAX_RETRIES` is configurable; jittered backoff; e2e tolerates and counts 409s. |
| Host ports 5432/27017/8080 are already in use | `POSTGRES_PORT`/`MONGO_PORT` overrides in compose and the Makefile. |
| React Flow in jsdom (ResizeObserver, DOMMatrix) | `test/setup.ts` mocks, and keep component tests to smoke level. |
| Parallel edges and self-loops render on top of each other | Custom `TransitionEdge` with offset and arc. If it slips, the fallback is labels only (not blocking). |
| Unbounded CEL program cache | Bounded in practice by the immutable definition set. Note it in the README; an LRU can be added later. |

---

## 7. Execution Order and Parallelism Timeline

| Phase | When | Work | Notes |
|---|---|---|---|
| **P0** | T0 → T0+1.5h | WP0 (coordinator) | Exit when `go build ./...` is green, `make up` is healthy, and the worktrees are created. |
| **P1a** | T0+1.5h → +2.5h | **WP3** (storetest+memory, merge ASAP); WP1, WP2 (with fakes), WP4, WP5 (schema/adapter code), WP6 (fake engine), WP7 all start in parallel | 7 agents. WP3 is short and blocks the test hookup of WP2/WP4/WP5/WP6. |
| **P1b** | +2.5h → +6h | Merge WP3 into main, then WP4/WP5/WP2/WP6 merge main and use storetest/memory. Merge WP1, then WP2 switches to the real CEL evaluator. | Merge order: WP3, WP1, WP2, WP4, WP5, WP6, WP7 (WP7 any time). The coordinator runs `make lint test` after each merge. |
| **P2** | +6h → +7h | Coordinator integration: `make test-integration`, the memory-driver smoke test of `cmd/server`, the editor against the live server | Fix-ups go back to the owning agent. |
| **P3** | +7h → +9h | WP8 e2e on both DBs, the receiver, the README | Any failing scenario is routed to the owning WP. |
| **P4** | final | `make ci` twice; tag v0.1.0 | |

**Critical path:** WP0, then WP3, then WP4/WP5 (Mongo transactions are the riskiest item) together with WP1 then WP2, then WP8. WP6 and WP7 have slack.

---

### Critical Files for Implementation
- /home/faizulg/workflow-engine/REQUIREMENTS.MD
- /home/faizulg/workflow-engine/internal/ports/store.go (to be created in WP0; the storage contract both adapters and the storetest suite depend on)
- /home/faizulg/workflow-engine/internal/domain/domain.go (to be created in WP0; canonical types including the additive `StateSeq` and `RejectState`)
- /home/faizulg/workflow-engine/internal/engine/types.go and /home/faizulg/workflow-engine/internal/engine/service.go (to be created in WP0; the engine and API contract)
- /home/faizulg/workflow-engine/internal/storetest/suite.go (WP3; the shared adapter contract suite)
- /home/faizulg/workflow-engine/docker-compose.yml (WP0; Postgres plus the single-node Mongo replica set)