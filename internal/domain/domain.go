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
