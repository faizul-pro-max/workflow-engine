package mongodb

import (
	"strconv"
	"time"

	"github.com/faizulg/workflow-engine/internal/domain"
)

// Private bson-tagged mirror structs. Domain types carry no bson tags and no
// bson/mongo type ever leaves this package.
//
// Free-form maps (StateSpec.Meta, PostActionSpec.Config, WorkflowInstance.EntityContext,
// AuditEntry.Details) are stored as native BSON documents (queryable). On read they
// are passed through normalizeMap so callers receive JSON-equivalent values
// (map[string]any / []any / float64 / string / bool / nil). nil maps are stored as
// BSON null and read back as nil; empty maps read back as empty maps.

type definitionDoc struct {
	ID           string          `bson:"_id"`
	WorkflowID   string          `bson:"workflow_id"`
	TenantID     string          `bson:"tenant_id"`
	Version      int             `bson:"version"`
	Name         string          `bson:"name"`
	InitialState string          `bson:"initial_state"`
	States       []stateDoc      `bson:"states"`
	Transitions  []transitionDoc `bson:"transitions"`
	CreatedAt    time.Time       `bson:"created_at"`
}

type stateDoc struct {
	ID       string         `bson:"id"`
	Label    string         `bson:"label"`
	Type     string         `bson:"type"`
	Category string         `bson:"category"`
	Meta     map[string]any `bson:"meta"`
}

type approvalConfigDoc struct {
	Required            bool   `bson:"required"`
	Strategy            string `bson:"strategy"`
	MinApprovals        int    `bson:"min_approvals"`
	PreventSelfApproval bool   `bson:"prevent_self_approval"`
	EligibleCount       int    `bson:"eligible_count"`
	RejectState         string `bson:"reject_state"`
}

type postActionDoc struct {
	Type   string         `bson:"type"`
	Target string         `bson:"target"`
	Config map[string]any `bson:"config"`
}

type transitionDoc struct {
	ID              string            `bson:"id"`
	Name            string            `bson:"name"`
	From            string            `bson:"from"`
	To              string            `bson:"to"`
	AllowedRoles    []string          `bson:"allowed_roles"`
	GuardExpression string            `bson:"guard_expression"`
	ApprovalConfig  approvalConfigDoc `bson:"approval_config"`
	PostActions     []postActionDoc   `bson:"post_actions"`
}

type instanceDoc struct {
	ID              string         `bson:"_id"`
	TenantID        string         `bson:"tenant_id"`
	EntityType      string         `bson:"entity_type"`
	EntityID        string         `bson:"entity_id"`
	WorkflowID      string         `bson:"workflow_id"`
	WorkflowVersion int            `bson:"workflow_version"`
	CurrentState    string         `bson:"current_state"`
	Status          string         `bson:"status"`
	Version         int64          `bson:"version"`
	StateSeq        int64          `bson:"state_seq"`
	CreatedBy       string         `bson:"created_by"`
	EntityContext   map[string]any `bson:"entity_context"`
	CreatedAt       time.Time      `bson:"created_at"`
	UpdatedAt       time.Time      `bson:"updated_at"`
}

type voteDoc struct {
	ID           string    `bson:"_id"`
	InstanceID   string    `bson:"instance_id"`
	TransitionID string    `bson:"transition_id"`
	FromState    string    `bson:"from_state"`
	RoundKey     string    `bson:"round_key"`
	ActorID      string    `bson:"actor_id"`
	Roles        []string  `bson:"roles"`
	Decision     string    `bson:"decision"`
	Comment      string    `bson:"comment"`
	VotedAt      time.Time `bson:"voted_at"`
}

type auditDoc struct {
	ID           string         `bson:"_id"`
	InstanceID   string         `bson:"instance_id"`
	WorkflowID   string         `bson:"workflow_id"`
	Version      int            `bson:"workflow_version"`
	TransitionID string         `bson:"transition_id"`
	FromState    string         `bson:"from_state"`
	ToState      string         `bson:"to_state"`
	ActorID      string         `bson:"actor_id"`
	Action       string         `bson:"action"`
	Outcome      string         `bson:"outcome"`
	Details      map[string]any `bson:"details"`
	OccurredAt   time.Time      `bson:"occurred_at"`
}

// outboxDoc stores Payload as a string so the exact bytes are preserved.
// LockedUntil has no omitempty: nil is stored as BSON null, which never matches
// the {$lte: now} claim filter.
type outboxDoc struct {
	ID          string     `bson:"_id"`
	InstanceID  string     `bson:"instance_id"`
	EventType   string     `bson:"event_type"`
	Payload     string     `bson:"payload"`
	Status      string     `bson:"status"`
	Attempts    int        `bson:"attempts"`
	MaxAttempts int        `bson:"max_attempts"`
	NextRetryAt time.Time  `bson:"next_retry_at"`
	LockedUntil *time.Time `bson:"locked_until"`
	LastError   string     `bson:"last_error"`
	CreatedAt   time.Time  `bson:"created_at"`
	UpdatedAt   time.Time  `bson:"updated_at"`
}

func definitionDocID(workflowID string, version int) string {
	return workflowID + ":" + strconv.Itoa(version)
}

// ---- definitions ----

func toDefinitionDoc(d domain.WorkflowDefinition) definitionDoc {
	doc := definitionDoc{
		ID:           definitionDocID(d.WorkflowID, d.Version),
		WorkflowID:   d.WorkflowID,
		TenantID:     d.TenantID,
		Version:      d.Version,
		Name:         d.Name,
		InitialState: d.InitialState,
		CreatedAt:    d.CreatedAt.UTC(),
	}
	if d.States != nil {
		doc.States = make([]stateDoc, len(d.States))
		for i, s := range d.States {
			doc.States[i] = stateDoc{ID: s.ID, Label: s.Label, Type: string(s.Type), Category: s.Category, Meta: s.Meta}
		}
	}
	if d.Transitions != nil {
		doc.Transitions = make([]transitionDoc, len(d.Transitions))
		for i, t := range d.Transitions {
			td := transitionDoc{
				ID: t.ID, Name: t.Name, From: t.From, To: t.To,
				AllowedRoles:    t.AllowedRoles,
				GuardExpression: t.GuardExpression,
				ApprovalConfig: approvalConfigDoc{
					Required:            t.ApprovalConfig.Required,
					Strategy:            string(t.ApprovalConfig.Strategy),
					MinApprovals:        t.ApprovalConfig.MinApprovals,
					PreventSelfApproval: t.ApprovalConfig.PreventSelfApproval,
					EligibleCount:       t.ApprovalConfig.EligibleCount,
					RejectState:         t.ApprovalConfig.RejectState,
				},
			}
			if t.PostActions != nil {
				td.PostActions = make([]postActionDoc, len(t.PostActions))
				for j, p := range t.PostActions {
					td.PostActions[j] = postActionDoc{Type: p.Type, Target: p.Target, Config: p.Config}
				}
			}
			doc.Transitions[i] = td
		}
	}
	return doc
}

func fromDefinitionDoc(doc definitionDoc) domain.WorkflowDefinition {
	d := domain.WorkflowDefinition{
		WorkflowID:   doc.WorkflowID,
		TenantID:     doc.TenantID,
		Version:      doc.Version,
		Name:         doc.Name,
		InitialState: doc.InitialState,
		CreatedAt:    doc.CreatedAt.UTC(),
	}
	if doc.States != nil {
		d.States = make([]domain.StateSpec, len(doc.States))
		for i, s := range doc.States {
			d.States[i] = domain.StateSpec{
				ID: s.ID, Label: s.Label, Type: domain.StateType(s.Type), Category: s.Category,
				Meta: normalizeMap(s.Meta),
			}
		}
	}
	if doc.Transitions != nil {
		d.Transitions = make([]domain.TransitionSpec, len(doc.Transitions))
		for i, t := range doc.Transitions {
			ts := domain.TransitionSpec{
				ID: t.ID, Name: t.Name, From: t.From, To: t.To,
				AllowedRoles:    t.AllowedRoles,
				GuardExpression: t.GuardExpression,
				ApprovalConfig: domain.ApprovalConfig{
					Required:            t.ApprovalConfig.Required,
					Strategy:            domain.ApprovalStrategy(t.ApprovalConfig.Strategy),
					MinApprovals:        t.ApprovalConfig.MinApprovals,
					PreventSelfApproval: t.ApprovalConfig.PreventSelfApproval,
					EligibleCount:       t.ApprovalConfig.EligibleCount,
					RejectState:         t.ApprovalConfig.RejectState,
				},
			}
			if t.PostActions != nil {
				ts.PostActions = make([]domain.PostActionSpec, len(t.PostActions))
				for j, p := range t.PostActions {
					ts.PostActions[j] = domain.PostActionSpec{Type: p.Type, Target: p.Target, Config: normalizeMap(p.Config)}
				}
			}
			d.Transitions[i] = ts
		}
	}
	return d
}

// ---- instances ----

func toInstanceDoc(in domain.WorkflowInstance) instanceDoc {
	return instanceDoc{
		ID:              in.InstanceID,
		TenantID:        in.TenantID,
		EntityType:      in.EntityType,
		EntityID:        in.EntityID,
		WorkflowID:      in.WorkflowID,
		WorkflowVersion: in.WorkflowVersion,
		CurrentState:    in.CurrentState,
		Status:          string(in.Status),
		Version:         in.Version,
		StateSeq:        in.StateSeq,
		CreatedBy:       in.CreatedBy,
		EntityContext:   in.EntityContext,
		CreatedAt:       in.CreatedAt.UTC(),
		UpdatedAt:       in.UpdatedAt.UTC(),
	}
}

func fromInstanceDoc(doc instanceDoc, votes []domain.ApprovalVote) domain.WorkflowInstance {
	return domain.WorkflowInstance{
		InstanceID:      doc.ID,
		TenantID:        doc.TenantID,
		EntityType:      doc.EntityType,
		EntityID:        doc.EntityID,
		WorkflowID:      doc.WorkflowID,
		WorkflowVersion: doc.WorkflowVersion,
		CurrentState:    doc.CurrentState,
		Status:          domain.InstanceStatus(doc.Status),
		Version:         doc.Version,
		StateSeq:        doc.StateSeq,
		CreatedBy:       doc.CreatedBy,
		Votes:           votes,
		EntityContext:   normalizeMap(doc.EntityContext),
		CreatedAt:       doc.CreatedAt.UTC(),
		UpdatedAt:       doc.UpdatedAt.UTC(),
	}
}

// ---- votes ----

func toVoteDoc(v domain.ApprovalVote) voteDoc {
	return voteDoc{
		ID:           v.VoteID,
		InstanceID:   v.InstanceID,
		TransitionID: v.TransitionID,
		FromState:    v.FromState,
		RoundKey:     v.RoundKey,
		ActorID:      v.ActorID,
		Roles:        v.Roles,
		Decision:     string(v.Decision),
		Comment:      v.Comment,
		VotedAt:      v.VotedAt.UTC(),
	}
}

func fromVoteDoc(doc voteDoc) domain.ApprovalVote {
	return domain.ApprovalVote{
		VoteID:       doc.ID,
		InstanceID:   doc.InstanceID,
		TransitionID: doc.TransitionID,
		FromState:    doc.FromState,
		RoundKey:     doc.RoundKey,
		ActorID:      doc.ActorID,
		Roles:        doc.Roles,
		Decision:     domain.VoteDecision(doc.Decision),
		Comment:      doc.Comment,
		VotedAt:      doc.VotedAt.UTC(),
	}
}

// ---- audit ----

func toAuditDoc(a domain.AuditEntry) auditDoc {
	return auditDoc{
		ID:           a.EventID,
		InstanceID:   a.InstanceID,
		WorkflowID:   a.WorkflowID,
		Version:      a.Version,
		TransitionID: a.TransitionID,
		FromState:    a.FromState,
		ToState:      a.ToState,
		ActorID:      a.ActorID,
		Action:       a.Action,
		Outcome:      a.Outcome,
		Details:      a.Details,
		OccurredAt:   a.OccurredAt.UTC(),
	}
}

func fromAuditDoc(doc auditDoc) domain.AuditEntry {
	return domain.AuditEntry{
		EventID:      doc.ID,
		InstanceID:   doc.InstanceID,
		WorkflowID:   doc.WorkflowID,
		Version:      doc.Version,
		TransitionID: doc.TransitionID,
		FromState:    doc.FromState,
		ToState:      doc.ToState,
		ActorID:      doc.ActorID,
		Action:       doc.Action,
		Outcome:      doc.Outcome,
		Details:      normalizeMap(doc.Details),
		OccurredAt:   doc.OccurredAt.UTC(),
	}
}

// ---- outbox ----

func toOutboxDoc(m domain.OutboxMessage) outboxDoc {
	doc := outboxDoc{
		ID:          m.MessageID,
		InstanceID:  m.InstanceID,
		EventType:   m.EventType,
		Payload:     string(m.Payload),
		Status:      string(m.Status),
		Attempts:    m.Attempts,
		MaxAttempts: m.MaxAttempts,
		NextRetryAt: m.NextRetryAt.UTC(),
		LastError:   m.LastError,
		CreatedAt:   m.CreatedAt.UTC(),
		UpdatedAt:   m.UpdatedAt.UTC(),
	}
	if m.LockedUntil != nil {
		t := m.LockedUntil.UTC()
		doc.LockedUntil = &t
	}
	return doc
}

func fromOutboxDoc(doc outboxDoc) domain.OutboxMessage {
	m := domain.OutboxMessage{
		MessageID:   doc.ID,
		InstanceID:  doc.InstanceID,
		EventType:   doc.EventType,
		Status:      domain.OutboxStatus(doc.Status),
		Attempts:    doc.Attempts,
		MaxAttempts: doc.MaxAttempts,
		NextRetryAt: doc.NextRetryAt.UTC(),
		LastError:   doc.LastError,
		CreatedAt:   doc.CreatedAt.UTC(),
		UpdatedAt:   doc.UpdatedAt.UTC(),
	}
	if doc.Payload != "" {
		m.Payload = []byte(doc.Payload)
	}
	if doc.LockedUntil != nil {
		t := doc.LockedUntil.UTC()
		m.LockedUntil = &t
	}
	return m
}

func toOutboxDocs(msgs []domain.OutboxMessage) []any {
	out := make([]any, len(msgs))
	for i, m := range msgs {
		out[i] = toOutboxDoc(m)
	}
	return out
}
