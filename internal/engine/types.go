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
	AllowedDecisions []domain.VoteDecision   `json:"allowed_decisions"`  // [] for non-approval transitions; never null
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
	Clock             func() time.Time           // default time.Now
	NewID             func(prefix string) string // default ids.New
	MaxRetries        int                        // default 5 (total attempts = MaxRetries+1)
	RetryBaseDelay    time.Duration              // default 5ms; backoff = base*2^attempt + rand[0,base)
	OutboxMaxAttempts int                        // default domain.DefaultOutboxMaxAttempts
	Logger            *slog.Logger
}
