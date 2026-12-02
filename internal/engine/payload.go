package engine

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/faizulg/workflow-engine/internal/domain"
	"github.com/faizulg/workflow-engine/internal/ids"
)

// newMessage builds a PENDING outbox message whose payload is p with EventID/EventType filled in.
func (e *Engine) newMessage(eventType string, now time.Time, p domain.EventPayload) (domain.OutboxMessage, error) {
	id := e.opts.NewID(ids.PrefixMessage)
	p.EventID = id
	p.EventType = eventType
	if p.Actor.Roles == nil {
		p.Actor.Roles = []string{}
	}
	body, err := json.Marshal(p)
	if err != nil {
		return domain.OutboxMessage{}, fmt.Errorf("encode event payload: %w", err)
	}
	return domain.OutboxMessage{
		MessageID:   id,
		InstanceID:  p.Instance.InstanceID,
		EventType:   eventType,
		Payload:     body,
		Status:      domain.OutboxPending,
		Attempts:    0,
		MaxAttempts: e.opts.OutboxMaxAttempts,
		NextRetryAt: now,
		CreatedAt:   now,
		UpdatedAt:   now,
	}, nil
}

// eventInstance snapshots inst for an event payload. Callers set Version to the post-commit version.
func eventInstance(inst domain.WorkflowInstance) domain.EventInstance {
	return domain.EventInstance{
		InstanceID:      inst.InstanceID,
		WorkflowID:      inst.WorkflowID,
		WorkflowVersion: inst.WorkflowVersion,
		EntityType:      inst.EntityType,
		EntityID:        inst.EntityID,
		CurrentState:    inst.CurrentState,
		Status:          inst.Status,
		Version:         inst.Version,
	}
}

// buildMessages returns the lifecycle message plus, for completed transitions only, one extra
// message per distinct post_action target (A10).
func (e *Engine) buildMessages(lifecycle string, completed bool, tr domain.TransitionSpec, now time.Time, base domain.EventPayload) ([]domain.OutboxMessage, error) {
	first, err := e.newMessage(lifecycle, now, base)
	if err != nil {
		return nil, err
	}
	msgs := []domain.OutboxMessage{first}
	if !completed {
		return msgs, nil
	}
	seen := map[string]bool{lifecycle: true}
	for _, pa := range tr.PostActions {
		if pa.Type != domain.PostActionWebhook && pa.Type != domain.PostActionEvent {
			continue
		}
		target := pa.Target
		if target == "" {
			target = domain.EventTransitionCompleted
		}
		if seen[target] {
			continue
		}
		seen[target] = true
		p := base
		paCopy := pa
		paCopy.Target = target
		p.PostAction = &paCopy
		m, err := e.newMessage(target, now, p)
		if err != nil {
			return nil, err
		}
		msgs = append(msgs, m)
	}
	return msgs, nil
}
