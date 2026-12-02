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
	MarkSent(ctx context.Context, messageID string, now time.Time) error                                         // -> SENT
	MarkRetry(ctx context.Context, messageID string, nextRetryAt time.Time, lastErr string, now time.Time) error // -> PENDING
	MarkFailed(ctx context.Context, messageID string, lastErr string, now time.Time) error                       // -> FAILED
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
	Init(ctx context.Context) error // idempotent: migrations (pg) / collections+indexes (mongo)
	Ping(ctx context.Context) error
	Close(ctx context.Context) error
}
