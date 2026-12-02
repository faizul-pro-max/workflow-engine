Here is a complete, vendor-neutral architecture and implementation specification in a single copyable block ready to hand off to Claude Code. It covers the three-layer architecture, canonical domain model, storage port and PostgreSQL/MongoDB adapter contracts, Go execution loop with optimistic concurrency and `cel-go`, outbox delivery, React Flow editor contract, and build sequence.

```markdown
# Visual Workflow & Approval Engine — Architecture & Implementation Spec (Go + React Flow + Vendor-Neutral DB)

## 1. System Overview & Goals
Build a Jira-style visual workflow editor and deterministic workflow/approval execution service that can integrate into a host SaaS application without tight coupling or single-database lock-in.

### Key Architectural Principles
- **Three clean layers:** Visual workflow canvas (React Flow), state machine & approval engine (Go), and SaaS integration boundary (REST/gRPC, dynamic available transitions, signed webhooks).
- **Versioned workflow definitions:** Workflows are versioned (`v1`, `v2`, ...). Active instances stay pinned to the `workflow_version` they started on so edits never corrupt in-flight approvals.
- **Database portability via Ports & Adapters:** Keep canonical domain structs, RBAC/quorum rules, `cel-go` guard evaluation, and retry logic database-agnostic. Isolate PostgreSQL (`pgx`) and MongoDB (`mongo-go-driver`) specifics inside repository/unit-of-work adapters.
- **Stateless actor & context injection:** Do not mirror SaaS users/roles into the workflow engine. Pass `actor` (`id`, `roles`) and `entity_context` on each call.

---

## 2. High-Level Architecture

```text
[ React Flow Editor ] ──(Versioned JSON Schema)──▶ [ Go Workflow Engine ]
         │                                               │         │
  (npm / iFrame / SDK)                     (RBAC, CEL, Quorum)  (Outbox / Webhooks)
                                                         ▼         ▼
                                              [ DB Adapter Port ] [ Host SaaS App ]
                                              (Postgres / Mongo)
```

---

## 3. Canonical Domain Model (Vendor-Neutral Go Types)

Keep domain types free of `pgx`, `sql`, or `primitive.ObjectID` tags. Map them to DB-specific schemas inside adapter packages.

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
	Category string         `json:"category,omitempty"` // e.g., TODO, IN_PROGRESS, DONE
	Meta     map[string]any `json:"meta,omitempty"`
}

type ApprovalConfig struct {
	Required            bool             `json:"required"`
	Strategy            ApprovalStrategy `json:"strategy,omitempty"`
	MinApprovals        int              `json:"min_approvals,omitempty"`
	PreventSelfApproval bool             `json:"prevent_self_approval,omitempty"`
	// Optional: eligible pool size if ALL strategy is used without explicit roster
	EligibleCount       int              `json:"eligible_count,omitempty"`
}

type PostActionSpec struct {
	Type   string         `json:"type"` // e.g., "WEBHOOK", "EVENT"
	Target string         `json:"target,omitempty"`
	Config map[string]any `json:"config,omitempty"`
}

type TransitionSpec struct {
	ID              string           `json:"id"`
	Name            string           `json:"name"`
	From            string           `json:"from"`
	To              string           `json:"to"`
	AllowedRoles    []string         `json:"allowed_roles"`
	GuardExpression string           `json:"guard_expression,omitempty"` // CEL expression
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
	RoundKey     string       `json:"round_key"` // e.g., "<from_state>:<transition_id>:<version>"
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
	Version         int64          `json:"version"` // Optimistic concurrency counter
	CreatedBy       string         `json:"created_by"`
	Votes           []ApprovalVote `json:"votes,omitempty"`
	EntityContext   map[string]any `json:"entity_context,omitempty"`
	CreatedAt       time.Time      `json:"created_at"`
	UpdatedAt       time.Time      `json:"updated_at"`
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
	Action       string         `json:"action"` // e.g., "VOTE_RECORDED", "TRANSITIONED", "REJECTED"
	Outcome      string         `json:"outcome"`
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
	MessageID    string       `json:"message_id"`
	InstanceID   string       `json:"instance_id"`
	EventType    string       `json:"event_type"` // e.g., "workflow.transition.completed", "workflow.vote.recorded"
	Payload      []byte       `json:"payload"`
	Status       OutboxStatus `json:"status"`
	Attempts     int          `json:"attempts"`
	MaxAttempts  int          `json:"max_attempts"`
	NextRetryAt  time.Time    `json:"next_retry_at"`
	LockedUntil  *time.Time   `json:"locked_until,omitempty"`
	LastError    string       `json:"last_error,omitempty"`
	CreatedAt    time.Time    `json:"created_at"`
	UpdatedAt    time.Time    `json:"updated_at"`
}
```

---

## 4. Canonical Workflow JSON Schema (UI <-> Engine Contract)

```json
{
  "workflow_id": "wf_customs_clearance",
  "version": 2,
  "initial_state": "draft",
  "states": [
    { "id": "draft", "label": "Draft", "type": "INITIAL", "category": "TODO" },
    { "id": "pending_check", "label": "Pending Checker", "type": "INTERMEDIATE", "category": "IN_PROGRESS" },
    { "id": "approved", "label": "Cleared for Submission", "type": "FINAL", "category": "DONE" },
    { "id": "rejected", "label": "Rejected", "type": "FINAL", "category": "DONE" }
  ],
  "transitions": [
    {
      "id": "tr_submit_review",
      "name": "Submit for Verification",
      "from": "draft",
      "to": "pending_check",
      "allowed_roles": ["agent_maker"],
      "guard_expression": "doc.has_invoice == true && doc.has_bol == true",
      "approval_config": {
        "required": false
      },
      "post_actions": [
        { "type": "WEBHOOK", "target": "workflow.transition.completed" }
      ]
    },
    {
      "id": "tr_approve",
      "name": "Approve & Sign Off",
      "from": "pending_check",
      "to": "approved",
      "allowed_roles": ["compliance_checker", "compliance_lead"],
      "guard_expression": "invoice.amount <= 100000 || doc.hs_verified == true",
      "approval_config": {
        "required": true,
        "strategy": "QUORUM",
        "min_approvals": 2,
        "prevent_self_approval": true
      },
      "post_actions": [
        { "type": "WEBHOOK", "target": "workflow.transition.completed" }
      ]
    }
  ]
}
```

---

## 5. Storage Ports & Vendor-Neutral Errors

Define sentinel domain errors so callers and retry loops never inspect DB-specific error codes directly:

```go
package ports

import (
	"context"
	"errors"
	"time"

	"yourmodule/internal/domain"
)

var (
	ErrNotFound        = errors.New("not found")
	ErrVersionConflict = errors.New("optimistic version conflict")
	ErrDuplicateVote   = errors.New("actor already voted in current approval round")
	ErrInvalidState    = errors.New("invalid state or transition")
	ErrForbidden       = errors.New("actor not permitted")
	ErrGuardFailed     = errors.New("guard condition not satisfied")
)

type TransitionCommit struct {
	ExpectedVersion int64
	Instance        domain.WorkflowInstance
	AppendedVote    *domain.ApprovalVote
	Audit           domain.AuditEntry
	Outbox          []domain.OutboxMessage
}

type WorkflowStore interface {
	CreateDefinition(ctx context.Context, def domain.WorkflowDefinition) error
	GetDefinition(ctx context.Context, workflowID string, version int) (domain.WorkflowDefinition, error)
	GetLatestDefinition(ctx context.Context, workflowID string) (domain.WorkflowDefinition, error)

	CreateInstance(ctx context.Context, inst domain.WorkflowInstance, audit domain.AuditEntry, outbox []domain.OutboxMessage) error
	GetInstance(ctx context.Context, instanceID string) (domain.WorkflowInstance, error)
	ListInstancesByEntity(ctx context.Context, entityType, entityID string) ([]domain.WorkflowInstance, error)
	GetAuditTrail(ctx context.Context, instanceID string) ([]domain.AuditEntry, error)

	// Atomically enforces ExpectedVersion and persists instance state, optional vote, audit entry, and outbox messages.
	CommitTransition(ctx context.Context, cmd TransitionCommit) (domain.WorkflowInstance, error)
}

type OutboxStore interface {
	ClaimPending(ctx context.Context, batchSize int, leaseDuration time.Duration, now time.Time) ([]domain.OutboxMessage, error)
	MarkSent(ctx context.Context, messageID string, now time.Time) error
	MarkRetry(ctx context.Context, messageID string, nextRetryAt time.Time, lastErr string, now time.Time) error
	MarkFailed(ctx context.Context, messageID string, lastErr string, now time.Time) error
}
```

---

## 6. Database Adapter Mapping (PostgreSQL vs. MongoDB)

| Concern | PostgreSQL Adapter (`pgx/v5`) | MongoDB Adapter (`go.mongodb.org/mongo-driver/mongo`) |
| :--- | :--- | :--- |
| **Definitions** | Table `workflow_definitions` (`workflow_id`, `version`, `definition_json` `JSONB`, `PRIMARY KEY (workflow_id, version)`) | Collection `workflow_definitions` with unique compound index `{workflow_id: 1, version: 1}` and embedded `states` & `transitions` |
| **Instances** | Table `workflow_instances` (`instance_id` PK, `workflow_id`, `workflow_version`, `current_state`, `status`, `version` `BIGINT`, `created_by`, `entity_context` `JSONB`, `updated_at`) | Collection `workflow_instances` (`_id: instance_id`, `version` `int64`, embedded `votes` array or separate `approval_votes` collection for high-volume voting) |
| **Votes** | Table `approval_votes` with `UNIQUE (instance_id, round_key, actor_id)` | Embedded `votes` array with `{ "votes.actor_id": { $ne: actorID } }` guard (or separate `approval_votes` collection with unique index on `{instance_id, round_key, actor_id}`) |
| **Optimistic Concurrency** | `UPDATE workflow_instances SET current_state=$1, status=$2, version=version+1, entity_context=$3, updated_at=$4 WHERE instance_id=$5 AND version=$6` | `FindOneAndUpdate` with filter `{_id: inst.InstanceID, version: cmd.ExpectedVersion}` and update `$set` + `$inc: {version: 1}` |
| **Atomic Multi-Write** | Single SQL transaction (`BEGIN` -> update instance + insert vote + insert audit + insert outbox -> `COMMIT`) | Replica-set transaction (`session.WithTransaction`) writing `workflow_instances`, `audit_logs`, and `outbox_events` (requires replica set even for single-node local/dev) |
| **Outbox Claiming** | `SELECT ... FROM outbox_events WHERE (status='PENDING' AND next_retry_at <= $1) OR (status='PROCESSING' AND locked_until <= $1) ORDER BY next_retry_at ASC FOR UPDATE SKIP LOCKED LIMIT $2`, then mark `PROCESSING` | `FindOneAndUpdate` loop claiming docs matching `{ $or: [{status: "PENDING", next_retry_at: {$lte: now}}, {status: "PROCESSING", locked_until: {$lte: now}}] }` and setting `status: "PROCESSING"`, `locked_until: now.Add(leaseDuration)` |
| **Error Translation** | Map `pgconn.PgError` (`23505` unique violation -> `ErrDuplicateVote` or `ErrVersionConflict`; `pgx.ErrNoRows` -> `ErrNotFound`) | Map `mongo.IsDuplicateKeyError` -> `ErrDuplicateVote`; `mongo.ErrNoDocuments` on `FindOneAndUpdate` with version filter -> `ErrVersionConflict` |

### Adapter Implementation Notes
- **Never leak SQL or BSON types** outside `internal/adapters/postgres` and `internal/adapters/mongodb`.
- **Keep `entity_context` flexible:** Accept `map[string]any` in the API/domain layer, serialize cleanly to `JSONB` in Postgres or BSON document in MongoDB, and pass it directly into `cel-go` variable bindings.
- **Keep transactions short:** Evaluate `cel-go` guards and RBAC/quorum rules *before* opening a DB transaction or issuing a conditional write. Only persist state changes, votes, audit entries, and outbox records inside the write/transaction.

---

## 7. Backend Execution Loop & Concurrency

### Transition Execution Steps (`ExecuteTransition`)
1. **Retry loop on `ErrVersionConflict`:** Wrap the read-evaluate-commit cycle in a bounded retry loop (e.g., max 5 retries with small jittered backoff) so concurrent approvers resolve cleanly without surfacing spurious 409 errors unless retries are exhausted.
2. **Load instance & pinned definition:** Fetch `WorkflowInstance` via `GetInstance`, then fetch `WorkflowDefinition` via `GetDefinition(ctx, inst.WorkflowID, inst.WorkflowVersion)`.
3. **Validate state & transition topology:** Ensure `inst.Status` is `ACTIVE` or `PENDING_APPROVAL` (not `COMPLETED` or `REJECTED`), and locate the requested transition where `tr.From == inst.CurrentState`.
4. **Enforce RBAC & self-approval rule:**
   - Check that at least one role in `actor.Roles` matches `tr.AllowedRoles`.
   - If `tr.ApprovalConfig.PreventSelfApproval` is true, reject if `actor.ID == inst.CreatedBy` (and optionally also check prior votes if needed).
5. **Evaluate guard expression (`cel-go`):**
   - Compile/cache `cel.Program` per `(workflow_id, version, transition_id)` so expressions are not reparsed on every request.
   - Pass merged `entity_context` (and optional `actor` metadata) into `prog.Eval(...)`. Require a boolean `true` result; return `ErrGuardFailed` otherwise.
6. **Process approval gate vs. immediate transition:**
   - **If `!tr.ApprovalConfig.Required`:** Advance `current_state = tr.To`, set `status` (`COMPLETED` if `tr.To` is `FINAL`, else `ACTIVE`), record `AuditEntry`, enqueue `OutboxMessage` (`workflow.transition.completed`), and call `CommitTransition`.
   - **If `tr.ApprovalConfig.Required`:**
     - Compute `roundKey = fmt.Sprintf("%s:%s:%d", tr.From, tr.ID, inst.WorkflowVersion)`.
     - Check if `actor.ID` already cast a vote in `roundKey`; if so, return `ErrDuplicateVote`.
     - Append `ApprovalVote` to the instance's current round votes.
     - If `decision == VoteReject`: transition to `REJECTED` (or configured reject target state), record `AuditEntry`, enqueue outbox event (`workflow.transition.rejected`), and commit.
     - If `decision == VoteApprove`: count approvals in `roundKey`:
       - `ANY_ONE`: quorum met when `approveCount >= 1`.
       - `QUORUM`: quorum met when `approveCount >= tr.ApprovalConfig.MinApprovals` (default `1` if unset).
       - `ALL`: quorum met when `eligibleCount > 0 && approveCount >= eligibleCount`.
     - If quorum is **not yet met**: keep `current_state = inst.CurrentState`, set `status = PENDING_APPROVAL`, record `AuditEntry` (`VOTE_RECORDED`), enqueue `OutboxMessage` (`workflow.vote.recorded`), and commit.
     - If quorum **is met**: advance `current_state = tr.To`, set `status` (`COMPLETED` if `tr.To` is `FINAL`, else `ACTIVE`), record `AuditEntry` (`TRANSITIONED`), enqueue `OutboxMessage` (`workflow.transition.completed`), and commit.

---

## 8. API & SaaS Integration Boundary

Keep the workflow service decoupled from host SaaS domain tables:

- **`POST /v1/workflows` & `POST /v1/workflows/{id}/versions`:** Validate graph invariants (unique state IDs, valid `initial_state`, no dangling `from`/`to` references, valid CEL syntax on `guard_expression`, valid `min_approvals >= 1` for `QUORUM`) and save an immutable version.
- **`POST /v1/instances`:** Start a workflow instance pinned to latest (or specified) version with `initial_state`, `created_by`, and initial `entity_context`.
- **`GET /v1/instances/{id}/available-transitions?actor_id=...&roles=...` (or POST with `entity_context`):** Evaluate topology, `allowed_roles`, `prevent_self_approval`, and `cel-go` guards against current state and context; return only transitions available to that actor right now so host UI buttons render dynamically.
- **`POST /v1/instances/{id}/transitions/{transition_id}`:** Execute transition or record approval vote:
  ```json
  {
    "actor": {
      "id": "usr_982",
      "roles": ["compliance_checker"]
    },
    "decision": "APPROVE",
    "comment": "Verified commercial invoice and HS code",
    "entity_context": {
      "invoice": { "amount": 45000 },
      "doc": { "has_invoice": true, "has_bol": true, "hs_verified": true }
    }
  }
  ```
- **Signed Outbox Webhooks:** Relay worker sends `POST` with headers `X-Event-ID`, `X-Event-Type`, `X-Signature-256` (HMAC-SHA256 over raw body using a shared webhook secret). Host SaaS app verifies HMAC and deduplicates by `X-Event-ID` to update its own business entity status.

---

## 9. Frontend: React Flow Visual Workflow Editor

- **Library:** `@xyflow/react` (React Flow).
- **Custom Nodes:**
  - `StateNode`: Displays state `label`, `type` badge (`INITIAL`, `INTERMEDIATE`, `FINAL`), and `category`.
- **Edges as Transitions:**
  - Represent transitions as edges between `StateNode`s (`source` = `from`, `target` = `to`) so conditions, roles, and approval policies stay attached to transitions rather than exploding node counts.
- **Inspector / Drawer:**
  - Clicking a node edits `id`, `label`, `type`, `category`.
  - Clicking an edge edits `name`, `allowed_roles`, `guard_expression` (with live CEL syntax validation), `approval_config` (`required`, `strategy`, `min_approvals`, `prevent_self_approval`), and `post_actions`.
- **Serialization & Embedding:**
  - Bidirectional mapper between React Flow `{ nodes, edges }` and the canonical `WorkflowDefinition` JSON.
  - Packageable as a component (`<WorkflowEditor definition={...} onChange={...} onPublish={...} />`) embeddable in host SaaS admin settings.

---

## 10. Suggested Build Sequence for Claude Code

1. **Core Domain & Ports (`internal/domain`, `internal/ports`):** Define canonical structs, sentinel errors, `WorkflowStore`, and `OutboxStore` interfaces.
2. **State Engine & CEL Evaluator (`internal/engine`):** Implement `ExecuteTransition`, `AvailableTransitions`, `cel-go` program caching, RBAC/self-approval checks, quorum evaluation, and optimistic conflict retry loop.
3. **Storage Adapters (`internal/adapters/postgres`, `internal/adapters/mongodb`):** Implement `WorkflowStore` and `OutboxStore` for both PostgreSQL (`pgx`) and MongoDB (`mongo-go-driver`), plus integration tests verifying optimistic concurrency, duplicate-vote prevention, and atomic outbox writes.
4. **HTTP API & Outbox Relay (`internal/api`, `internal/outbox`):** Expose REST endpoints, HMAC-signed webhook dispatcher with lease claiming and exponential backoff retries, and audit history endpoint.
5. **React Flow Editor (`web/workflow-editor`):** Build custom state nodes, transition edge inspector drawer, CEL validation feedback, and canonical JSON import/export.

```


## HLD

Here is the **High-Level Design (HLD)** and **Low-Level Design (LLD)** for every feature in the workflow and approval engine, structured for **Golang**, **React Flow** (`@xyflow/react`), **CEL** (`cel-go` / `cel-expr/cel-go`), and vendor-neutral persistence adapters (**PostgreSQL** via `pgx/v5` and **MongoDB** via `go.mongodb.org/mongo-driver/v2`).

---

## 1. Workflow Definition & Versioning Service

### High-Level Design (HLD)

* **Purpose:** Create, validate, and publish immutable workflow graph definitions (`v1`, `v2`, ...) so active workflow instances remain pinned to the exact version they started on.
* **Key Responsibilities:**
* Validate graph invariants (non-empty `states`, single valid `initial_state`, no orphan/dangling edge endpoints, valid `QUORUM` `min_approvals` greater than or equal to 1).
* Pre-compile and validate all `guard_expression` strings using Common Expression Language (`cel-go`) before persisting a version.
* Persist immutable snapshots via the `WorkflowStore` port (`CreateDefinition`, `GetDefinition`, `GetLatestDefinition`).



### Low-Level Design (LLD)

* **Validator Pipeline (`internal/definition/validator.go`):**
1. `validateStates(def.States, def.InitialState)`: Check unique non-empty `ID`, confirm `InitialState` exists and is `StateInitial`, and confirm at least one `StateFinal` exists.
2. `validateTransitions(def.Transitions, stateMap)`: Confirm `From` and `To` exist in `stateMap`, `AllowedRoles` is non-empty, and `ApprovalConfig` rules are consistent (`min_approvals >= 1` for `ApprovalQuorum`; `eligible_count >= 1` for `ApprovalAll`).
3. `validateGuards(def.Transitions, celCompiler)`: Parse and type-check each non-empty `GuardExpression` against declared context variables (`doc`, `invoice`, `actor`). Reject publish with `400 Bad Request` on compile or type errors.


* **Immutability & Version Allocation:**
* When publishing a new version, read latest version `N`, assign `N + 1`, stamp `CreatedAt` in UTC, and rely on a unique constraint/index on `(workflow_id, version)` to reject concurrent duplicate version writes.



---

## 2. State Machine & Transition Execution Engine

### High-Level Design (HLD)

* **Purpose:** Deterministically execute state transitions and approval votes against a pinned workflow definition and caller-supplied `entity_context` without coupling to host SaaS database schemas.
* **Key Responsibilities:**
* Enforce instance lifecycle validity (`ACTIVE` and `PENDING_APPROVAL` can transition; `COMPLETED` and `REJECTED` are terminal).
* Enforce role-based access control (`allowed_roles`) and self-approval prevention (`prevent_self_approval`).
* Evaluate guard expressions at runtime using cached `cel-go` AST/programs.
* Handle concurrent updates safely via optimistic concurrency (`version` counter + bounded retry loop) and atomic multi-record commits (`Instance` + `Vote` + `Audit` + `Outbox`).



### Low-Level Design (LLD)

* **Execution Loop (`internal/engine/executor.go`):**
```text
ExecuteTransition(ctx, req)
  └── loop attempt = 0..maxRetries (e.g. 5, jittered backoff)
        ├── inst = store.GetInstance(ctx, req.InstanceID)
        ├── def  = store.GetDefinition(ctx, inst.WorkflowID, inst.WorkflowVersion)
        ├── validateStatus(inst.Status) -> ErrInvalidState if terminal
        ├── tr = findTransition(def, inst.CurrentState, req.TransitionID) -> ErrInvalidState if missing
        ├── checkRBAC(req.Actor.Roles, tr.AllowedRoles) -> ErrForbidden
        ├── if tr.ApprovalConfig.PreventSelfApproval && req.Actor.ID == inst.CreatedBy -> ErrForbidden
        ├── evalGuard(tr.GuardExpression, mergeContext(inst.EntityContext, req.EntityContext, req.Actor)) -> ErrGuardFailed if false
        ├── buildNextStateAndEvents(inst, tr, req, now)
        ├── res, err = store.CommitTransition(ctx, TransitionCommit{ ExpectedVersion: inst.Version, ... })
        ├── if errors.Is(err, ports.ErrVersionConflict): continue (retry)
        └── return res, err

```


* **Decision & Quorum Branching:**
* **No approval required (`!tr.ApprovalConfig.Required`):** Set `current_state = tr.To`, set `status = StatusCompleted` if target state `Type == StateFinal` else `StatusActive`, emit `AuditEntry` (`action: "TRANSITIONED"`) and `OutboxMessage` (`event_type: "workflow.transition.completed"`).
* **Approval required (`tr.ApprovalConfig.Required`):**
* Compute `roundKey = fmt.Sprintf("%s:%s:%d", tr.From, tr.ID, inst.WorkflowVersion)`.
* Check existing votes matching `RoundKey` and `ActorID == req.Actor.ID`; if present, return `ErrDuplicateVote`.
* Append `ApprovalVote` (`VotedAt: now.UTC()`).
* If `req.Decision == VoteReject`: transition to `StatusRejected` (or configured reject state), emit `AuditEntry` (`action: "REJECTED"`) and `OutboxMessage` (`event_type: "workflow.transition.rejected"`).
* If `req.Decision == VoteApprove`: count `approveCount` for `roundKey`:
* `ApprovalAnyOne`: met when `approveCount >= 1`.
* `ApprovalQuorum`: met when `approveCount >= max(1, tr.ApprovalConfig.MinApprovals)`.
* `ApprovalAll`: met when `tr.ApprovalConfig.EligibleCount > 0 && approveCount >= tr.ApprovalConfig.EligibleCount`.


* If **not met**: keep `current_state = inst.CurrentState`, set `status = StatusPendingApproval`, emit `AuditEntry` (`action: "VOTE_RECORDED"`) and `OutboxMessage` (`event_type: "workflow.vote.recorded"`).
* If **met**: advance `current_state = tr.To`, set `status = StatusCompleted` if target `Type == StateFinal` else `StatusActive`, emit `AuditEntry` (`action: "TRANSITIONED"`) and `OutboxMessage` (`event_type: "workflow.transition.completed"`).





---

## 3. Guard & Policy Evaluation Engine (`cel-go`)

### High-Level Design (HLD)

* **Purpose:** Evaluate dynamic transition conditions (such as document completeness or invoice thresholds) safely and deterministically without executing arbitrary code.
* **Key Responsibilities:**
* Compile expressions once and cache executable programs in memory.
* Bind runtime `entity_context` and `actor` claims into a sandboxed evaluation environment.
* Return explicit boolean decisions (`true` / `false`) and surface evaluation errors cleanly.



### Low-Level Design (LLD)

* **Program Cache (`internal/rules/cel_evaluator.go`):**
* Cache key: `fmt.Sprintf("%s:v%d:%s", workflowID, version, transitionID)` stored in a thread-safe map (`sync.RWMutex` or `sync.Map`).
* Environment declarations: `doc` (`dyn`), `invoice` (`dyn`), `actor` (`dyn`), plus fallback lookup map `ctx` (`map[string]any`) so expressions can reference top-level or nested keys consistently.
* Evaluation contract:
1. If `GuardExpression == ""` (whitespace-trimmed), return `true, nil`.
2. Retrieve or compile+cache `cel.Program` with `cel.EvalOptions(cel.OptTrackState)`.
3. Call `prg.Eval(activation)`. Convert result via `out.Value()`; require `bool` (`true` passes, `false` returns `ErrGuardFailed`, non-boolean or runtime error returns wrapped evaluation error).





---

## 4. Vendor-Neutral Storage & Persistence Adapters

### High-Level Design (HLD)

* **Purpose:** Isolate database-specific queries, transactions, indexes, and error codes behind `ports.WorkflowStore` and `ports.OutboxStore` so PostgreSQL and MongoDB both implement the exact same contract.
* **Key Responsibilities:**
* Enforce optimistic concurrency (`ExpectedVersion`) on every instance update.
* Prevent duplicate votes within the same approval round.
* Atomically persist instance state, votes, audit entries, and outbox records.
* Translate vendor errors into `ports` sentinel errors (`ErrVersionConflict`, `ErrDuplicateVote`, `ErrNotFound`).



### Low-Level Design (LLD)

* **PostgreSQL Adapter (`internal/adapters/postgres` using `pgx/v5`):**
* **Tables:** `workflow_definitions` (`workflow_id`, `version`, `definition_json JSONB`, `created_at`), `workflow_instances` (`instance_id`, `tenant_id`, `entity_type`, `entity_id`, `workflow_id`, `workflow_version`, `current_state`, `status`, `version BIGINT`, `created_by`, `entity_context JSONB`, `created_at`, `updated_at`), `approval_votes` (`vote_id`, `instance_id`, `round_key`, `transition_id`, `from_state`, `actor_id`, `roles JSONB`, `decision`, `comment`, `voted_at`, `UNIQUE (instance_id, round_key, actor_id)`), `audit_logs` (`event_id`, `instance_id`, `payload_json JSONB`, `occurred_at`), `outbox_events` (`message_id`, `instance_id`, `event_type`, `payload JSONB`, `status`, `attempts`, `max_attempts`, `next_retry_at`, `locked_until`, `last_error`, `created_at`, `updated_at`).
* **`CommitTransition` flow:** Open `tx, err := pool.BeginTx(ctx, pgx.TxOptions{})`. Run `UPDATE workflow_instances SET current_state=$1, status=$2, version=version+1, entity_context=$3, updated_at=$4 WHERE instance_id=$5 AND version=$6`. Check `tag.RowsAffected() == 0` -> rollback and return `ports.ErrVersionConflict`. Insert `AppendedVote` (if non-nil; map `23505` to `ports.ErrDuplicateVote`), insert `Audit`, insert `Outbox` rows, and call `tx.Commit(ctx)`.


* **MongoDB Adapter (`internal/adapters/mongodb` using `go.mongodb.org/mongo-driver/v2`):**
* **Collections & Indexes:**
* `workflow_definitions`: unique index on `(workflow_id, version)`.
* `workflow_instances`: `_id` as `instance_id`, index on `(entity_type, entity_id)`, and unique partial/compound index on votes if storing votes in a separate `approval_votes` collection for high-volume workflows.
* `audit_logs`: index on `(instance_id, occurred_at)`.
* `outbox_events`: compound index on `(status, next_retry_at)` and `(status, locked_until)`.


* **`CommitTransition` flow:** Start session `sess, err := client.StartSession()`. Inside `sess.WithTransaction(ctx, ...)`:
1. If `cmd.AppendedVote != nil`, update/filter with `{_id: inst.InstanceID, version: cmd.ExpectedVersion, "votes": { $not: { $elemMatch: { round_key: vote.RoundKey, actor_id: vote.ActorID } } }}` and `$push: { votes: vote }`, or insert into `approval_votes` (mapping duplicate key `11000` to `ports.ErrDuplicateVote`).
2. `FindOneAndUpdate` on `workflow_instances` with filter `{_id: inst.InstanceID, version: cmd.ExpectedVersion}` and `$set` state/status/context/updated_at + `$inc: {version: 1}`. If `errors.Is(err, mongo.ErrNoDocuments)` -> abort and return `ports.ErrVersionConflict`.
3. Insert `Audit` into `audit_logs` and `Outbox` documents into `outbox_events`.





---

## 5. Transactional Outbox & Signed Webhook Relay

### High-Level Design (HLD)

* **Purpose:** Reliably deliver state change and vote events to the host SaaS application after database commit without losing events on crashes or network failures.
* **Key Responsibilities:**
* Claim due or lease-expired `outbox_events` without duplicate claiming across multiple Go engine replicas.
* Dispatch signed HTTP webhooks (`HMAC-SHA256`) with idempotency headers (`X-Event-ID`).
* Apply exponential backoff with jitter and mark terminal failures (`OutboxFailed`) after `MaxAttempts`.



### Low-Level Design (LLD)

* **Relay Worker (`internal/outbox/relay.go`):**
* **Claiming:**
* *Postgres:* `UPDATE outbox_events SET status = 'PROCESSING', locked_until = $1::timestamptz + ($2::bigint * interval '1 millisecond'), updated_at = $1 WHERE message_id IN (SELECT message_id FROM outbox_events WHERE (status = 'PENDING' AND next_retry_at <= $1) OR (status = 'PROCESSING' AND locked_until <= $1) ORDER BY next_retry_at ASC FOR UPDATE SKIP LOCKED LIMIT $3) RETURNING ...`
* *MongoDB:* Loop up to `batchSize` calling `FindOneAndUpdate` on `{ $or: [{status: "PENDING", next_retry_at: {$lte: now}}, {status: "PROCESSING", locked_until: {$lte: now}}] }` with `$set: {status: "PROCESSING", locked_until: now.Add(leaseDuration), updated_at: now}`.


* **Signing & Delivery:**
* Compute `sig = hex(hmac_sha256(webhookSecret, rawPayload))`.
* Send `POST` to target webhook URL with headers: `Content-Type: application/json`, `X-Event-ID: <message_id>`, `X-Event-Type: <event_type>`, `X-Signature-256: sha256=<sig>`.
* Treat HTTP `2xx` (`200-299`) as success -> `MarkSent`.
* On non-`2xx` or transport error: increment `attempts`; if `attempts >= max_attempts`, call `MarkFailed`; otherwise compute `backoff = min(base * 2^attempts + jitter, maxBackoff)` and call `MarkRetry` with `nextRetryAt = now.Add(backoff)` and `status = OutboxPending`.





---

## 6. SaaS Integration API & Dynamic Action Discovery

### High-Level Design (HLD)

* **Purpose:** Expose a clean HTTP/REST (and optional gRPC) boundary so the host SaaS application starts instances, fetches actor-specific valid actions, triggers transitions/votes, and inspects audit history without replicating user tables into the workflow service.
* **Key Responsibilities:**
* Compute available transitions dynamically per caller (`actor_id`, `roles`) and current `entity_context`.
* Enforce caller authentication/tenant scoping at the API boundary before invoking the engine.



### Low-Level Design (LLD)

* **Endpoints (`internal/api/handlers.go`):**
* `POST /v1/workflows` & `POST /v1/workflows/{workflow_id}/versions`: Parse JSON `WorkflowDefinition`, run validator + CEL compiler, persist new version, return `201 Created`.
* `POST /v1/instances`: Create instance with `workflow_id` (or latest), `entity_type`, `entity_id`, `created_by`, initial `entity_context`, initial `AuditEntry` (`action: "CREATED"`), and `OutboxMessage` (`event_type: "workflow.instance.created"`).
* `POST /v1/instances/{instance_id}/available-transitions`: Load instance + pinned definition; iterate transitions where `tr.From == inst.CurrentState`; check RBAC, `prevent_self_approval`, duplicate vote in current `roundKey`, and `cel-go` guard against merged context; return eligible transitions (with `requires_approval`, `strategy`, `remaining_approvals`).
* `POST /v1/instances/{instance_id}/transitions/{transition_id}`: Decode actor (`id`, `roles`), optional `decision` (`APPROVE` or `REJECT`), optional `comment`, and `entity_context`; call `ExecuteTransition`; map domain errors (`ErrNotFound` -> `404`, `ErrForbidden` -> `403`, `ErrGuardFailed` / `ErrInvalidState` / `ErrDuplicateVote` -> `422`, `ErrVersionConflict` after retries -> `409`).
* `GET /v1/instances/{instance_id}/audit`: Return ordered `[]AuditEntry` from `GetAuditTrail`.



---

## 7. React Flow Visual Workflow Editor (`@xyflow/react`)

### High-Level Design (HLD)

* **Purpose:** Provide an embeddable visual canvas for building and editing Jira-style state graphs, transition rules, approval quorums, and CEL guard conditions, serialized to and from the canonical `WorkflowDefinition` JSON.
* **Key Responsibilities:**
* Render typed state nodes (`INITIAL`, `INTERMEDIATE`, `FINAL`) and directed transition edges (`source` -> `target`).
* Edit node and edge business metadata in a contextual side drawer with instant client-side validation.
* Export/import canonical JSON and expose a clean embeddable component (`<WorkflowEditor/>`) for host SaaS admin panels.



### Low-Level Design (LLD)

* **Component & State Structure (`web/workflow-editor`):**
* **Canvas Wrapper:** Client component wrapped in `<ReactFlowProvider>` using `@xyflow/react` (`v12`/`v13` compatible). Keep custom node and edge components memoized (`React.memo`) and subscribe to narrow state slices so dragging one node does not re-render the entire graph.
* **Custom Node (`StateNode`):** Displays `data.label`, `data.type` badge (`INITIAL`, `INTERMEDIATE`, `FINAL`), `data.category`, and source/target connection handles (`Handle`).
* **Transition Edge & Inspector Drawer:**
* Clicking an edge selects `selectedEdgeId` and opens `TransitionDrawer`.
* Drawer form fields map 1:1 to `TransitionSpec`: `name`, `allowed_roles` (tag/multi-select input), `guard_expression` (code/text input with live syntax check), `approval_config.required` toggle, `strategy` (`ANY_ONE`, `QUORUM`, `ALL`), `min_approvals` numeric input, `prevent_self_approval` checkbox, and `post_actions` list.


* **Bidirectional Serializer (`serializer.ts`):**
* `definitionToGraph(def: WorkflowDefinition): { nodes: Node[]; edges: Edge[] }`: Maps each `StateSpec` to a `Node` (using stored `meta.position` if present or auto-layout coordinates) and each `TransitionSpec` to an `Edge` (`source: tr.from`, `target: tr.to`, `data: tr`).
* `graphToDefinition(nodes: Node[], edges: Edge[], baseMeta): WorkflowDefinition`: Reconstructs `states` (persisting visual `position` inside `state.meta.position`) and `transitions`, running client-side graph checks before emitting `onSave` / `onPublish`.



