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
