package engine

import (
	"context"
	"fmt"
	"strings"

	"github.com/faizulg/workflow-engine/internal/domain"
	"github.com/faizulg/workflow-engine/internal/ids"
)

// CreateInstance starts a new instance at the definition's initial state.
func (e *Engine) CreateInstance(ctx context.Context, req CreateInstanceRequest) (domain.WorkflowInstance, error) {
	if strings.TrimSpace(req.WorkflowID) == "" {
		return domain.WorkflowInstance{}, fmt.Errorf("%w: workflow_id is required", ErrInvalidRequest)
	}
	if strings.TrimSpace(req.CreatedBy) == "" {
		return domain.WorkflowInstance{}, fmt.Errorf("%w: created_by is required", ErrInvalidRequest)
	}
	def, err := e.GetDefinition(ctx, req.TenantID, req.WorkflowID, req.WorkflowVersion)
	if err != nil {
		return domain.WorkflowInstance{}, err
	}
	entityCtx, err := NormalizeContext(req.EntityContext)
	if err != nil {
		return domain.WorkflowInstance{}, err
	}

	now := e.now()
	tenant := req.TenantID
	if tenant == "" {
		tenant = def.TenantID
	}
	inst := domain.WorkflowInstance{
		InstanceID:      e.opts.NewID(ids.PrefixInstance),
		TenantID:        tenant,
		EntityType:      req.EntityType,
		EntityID:        req.EntityID,
		WorkflowID:      def.WorkflowID,
		WorkflowVersion: def.Version,
		CurrentState:    def.InitialState,
		Status:          domain.StatusActive,
		Version:         1,
		StateSeq:        0,
		CreatedBy:       req.CreatedBy,
		EntityContext:   entityCtx,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	audit := domain.AuditEntry{
		EventID:    e.opts.NewID(ids.PrefixEvent),
		InstanceID: inst.InstanceID,
		WorkflowID: inst.WorkflowID,
		Version:    inst.WorkflowVersion,
		ToState:    inst.CurrentState,
		ActorID:    req.CreatedBy,
		Action:     domain.AuditActionCreated,
		Outcome:    string(inst.Status),
		OccurredAt: now,
	}
	msg, err := e.newMessage(domain.EventInstanceCreated, now, domain.EventPayload{
		OccurredAt: now,
		TenantID:   inst.TenantID,
		Instance:   eventInstance(inst),
		Actor:      domain.EventActor{ID: req.CreatedBy, Roles: []string{}},
	})
	if err != nil {
		return domain.WorkflowInstance{}, err
	}
	if err := e.store.CreateInstance(ctx, inst, audit, []domain.OutboxMessage{msg}); err != nil {
		return domain.WorkflowInstance{}, err
	}
	return inst, nil
}

// GetInstance returns an instance (with votes) visible to the caller.
func (e *Engine) GetInstance(ctx context.Context, tenantID, instanceID string) (domain.WorkflowInstance, error) {
	return e.loadInstance(ctx, tenantID, instanceID)
}

// ListInstancesByEntity lists instances for an entity, dropping those invisible to the caller.
func (e *Engine) ListInstancesByEntity(ctx context.Context, tenantID, entityType, entityID string) ([]domain.WorkflowInstance, error) {
	all, err := e.store.ListInstancesByEntity(ctx, entityType, entityID)
	if err != nil {
		return nil, err
	}
	out := make([]domain.WorkflowInstance, 0, len(all))
	for _, inst := range all {
		if visible(tenantID, inst.TenantID) {
			out = append(out, inst)
		}
	}
	return out, nil
}

// GetAuditTrail returns the audit trail of a visible instance (ErrNotFound otherwise).
func (e *Engine) GetAuditTrail(ctx context.Context, tenantID, instanceID string) ([]domain.AuditEntry, error) {
	if _, err := e.loadInstance(ctx, tenantID, instanceID); err != nil {
		return nil, err
	}
	trail, err := e.store.GetAuditTrail(ctx, instanceID)
	if err != nil {
		return nil, err
	}
	if trail == nil {
		trail = []domain.AuditEntry{}
	}
	return trail, nil
}
