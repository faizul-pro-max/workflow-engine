package storetest

import (
	"encoding/json"
	"time"

	"github.com/faizulg/workflow-engine/internal/domain"
	"github.com/faizulg/workflow-engine/internal/ids"
)

// BaseTime is the fixed, millisecond-truncated UTC reference time of every fixture.
var BaseTime = time.Date(2026, time.January, 15, 10, 30, 0, 123_000_000, time.UTC)

// At returns BaseTime+d, UTC and truncated to milliseconds.
func At(d time.Duration) time.Time { return BaseTime.Add(d).UTC().Truncate(time.Millisecond) }

// NewDefinition returns a definition exercising every field: nested state meta,
// a guard, a full approval_config (including reject_state) and post_actions with
// nested config.
func NewDefinition(id string, v int) domain.WorkflowDefinition {
	return domain.WorkflowDefinition{
		WorkflowID:   id,
		TenantID:     "tenant-a",
		Version:      v,
		Name:         "Invoice approval",
		InitialState: "draft",
		States: []domain.StateSpec{
			{ID: "draft", Label: "Draft", Type: domain.StateInitial, Category: "open"},
			{ID: "review", Label: "In review", Type: domain.StateIntermediate, Category: "open",
				Meta: map[string]any{
					"ui":     map[string]any{"x": 120.5, "y": 80.0, "color": "#ffcc00"},
					"tags":   []any{"finance", "l2"},
					"sla_ms": 3600000.0,
					"strict": true,
				}},
			{ID: "approved", Label: "Approved", Type: domain.StateFinal, Category: "done"},
			{ID: "rejected", Label: "Rejected", Type: domain.StateFinal, Category: "done"},
		},
		Transitions: []domain.TransitionSpec{
			{
				ID: "submit", Name: "Submit", From: "draft", To: "review",
				AllowedRoles:    []string{"maker"},
				GuardExpression: "doc.amount > 0",
			},
			{
				ID: "approve", Name: "Approve", From: "review", To: "approved",
				AllowedRoles:    []string{"checker", "manager"},
				GuardExpression: `has(doc.amount) && doc.amount < 100000.0`,
				ApprovalConfig: domain.ApprovalConfig{
					Required:            true,
					Strategy:            domain.ApprovalQuorum,
					MinApprovals:        2,
					PreventSelfApproval: true,
					EligibleCount:       3,
					RejectState:         "rejected",
				},
				PostActions: []domain.PostActionSpec{
					{Type: domain.PostActionWebhook, Target: "invoice.approved",
						Config: map[string]any{
							"headers": map[string]any{"x-team": "ap"},
							"retry":   map[string]any{"max": 3.0, "backoff": []any{1.0, 2.0, 4.0}},
						}},
					{Type: domain.PostActionEvent},
				},
			},
		},
		CreatedAt: BaseTime,
	}
}

// NewInstance returns a fresh ACTIVE instance (version 1, state_seq 0) of def in
// its initial state, with a fresh instance id and a rich entity context.
func NewInstance(def domain.WorkflowDefinition) domain.WorkflowInstance {
	return domain.WorkflowInstance{
		InstanceID:      ids.New(ids.PrefixInstance),
		TenantID:        def.TenantID,
		EntityType:      "invoice",
		EntityID:        "INV-001",
		WorkflowID:      def.WorkflowID,
		WorkflowVersion: def.Version,
		CurrentState:    def.InitialState,
		Status:          domain.StatusActive,
		Version:         1,
		StateSeq:        0,
		CreatedBy:       "alice",
		EntityContext: map[string]any{
			"doc": map[string]any{
				"amount":   1250.75,
				"currency": "EUR",
				"lines":    []any{map[string]any{"sku": "A-1", "qty": 2.0}, map[string]any{"sku": "B-2", "qty": 1.0}},
				"flags":    map[string]any{"urgent": true, "audited": false},
			},
			"tags":  []any{"q1", 7.0, false, nil},
			"note":  nil,
			"ratio": 0.25,
		},
		CreatedAt: BaseTime,
		UpdatedAt: BaseTime,
	}
}

// NewAudit returns a CREATED audit entry for inst, occurring at inst.UpdatedAt.
func NewAudit(inst domain.WorkflowInstance) domain.AuditEntry {
	return domain.AuditEntry{
		EventID:    ids.New(ids.PrefixEvent),
		InstanceID: inst.InstanceID,
		WorkflowID: inst.WorkflowID,
		Version:    inst.WorkflowVersion,
		FromState:  "",
		ToState:    inst.CurrentState,
		ActorID:    inst.CreatedBy,
		Action:     domain.AuditActionCreated,
		Outcome:    string(inst.Status),
		Details:    map[string]any{"source": "storetest", "nested": map[string]any{"n": 1.0, "list": []any{"a", "b"}}},
		OccurredAt: inst.UpdatedAt,
	}
}

// NewMessage returns a PENDING outbox message for instanceID, due at nextRetryAt,
// whose payload is a JSON-encoded domain.EventPayload.
func NewMessage(instanceID string, nextRetryAt time.Time) domain.OutboxMessage {
	id := ids.New(ids.PrefixMessage)
	payload, err := json.Marshal(domain.EventPayload{
		EventID:    id,
		EventType:  domain.EventInstanceCreated,
		OccurredAt: BaseTime,
		TenantID:   "tenant-a",
		Instance: domain.EventInstance{
			InstanceID: instanceID, WorkflowID: "wf", WorkflowVersion: 1,
			CurrentState: "draft", Status: domain.StatusActive, Version: 1,
		},
		Actor: domain.EventActor{ID: "alice", Roles: []string{"maker"}},
	})
	if err != nil {
		panic(err)
	}
	return domain.OutboxMessage{
		MessageID:   id,
		InstanceID:  instanceID,
		EventType:   domain.EventInstanceCreated,
		Payload:     payload,
		Status:      domain.OutboxPending,
		Attempts:    0,
		MaxAttempts: domain.DefaultOutboxMaxAttempts,
		NextRetryAt: nextRetryAt.UTC().Truncate(time.Millisecond),
		CreatedAt:   BaseTime,
		UpdatedAt:   BaseTime,
	}
}

// NewVote returns an APPROVE vote by actor in roundKey, cast at votedAt.
func NewVote(inst domain.WorkflowInstance, roundKey, actor string, votedAt time.Time) domain.ApprovalVote {
	return domain.ApprovalVote{
		VoteID:       ids.New(ids.PrefixVote),
		InstanceID:   inst.InstanceID,
		TransitionID: "approve",
		FromState:    "review",
		RoundKey:     roundKey,
		ActorID:      actor,
		Roles:        []string{"checker", "auditor"},
		Decision:     domain.VoteApprove,
		Comment:      "looks good to " + actor,
		VotedAt:      votedAt,
	}
}
