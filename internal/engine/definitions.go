package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/faizulg/workflow-engine/internal/definition"
	"github.com/faizulg/workflow-engine/internal/domain"
	"github.com/faizulg/workflow-engine/internal/ports"
)

// CreateWorkflow stores version 1 of a new workflow definition.
func (e *Engine) CreateWorkflow(ctx context.Context, tenantID string, def domain.WorkflowDefinition) (domain.WorkflowDefinition, error) {
	def = definition.Normalize(def)
	if def.TenantID != "" && tenantID != "" && def.TenantID != tenantID {
		return domain.WorkflowDefinition{}, fmt.Errorf("%w: tenant_id %q does not match caller tenant", ErrInvalidRequest, def.TenantID)
	}
	if tenantID != "" {
		def.TenantID = tenantID
	}
	def.Version = 1
	def.CreatedAt = e.now()
	if err := definition.Validate(def, e.eval).Err(); err != nil {
		return domain.WorkflowDefinition{}, err
	}

	if _, err := e.store.GetLatestDefinition(ctx, def.WorkflowID); err == nil {
		return domain.WorkflowDefinition{}, fmt.Errorf("%w: workflow %q", ports.ErrAlreadyExists, def.WorkflowID)
	} else if !errors.Is(err, ports.ErrNotFound) {
		return domain.WorkflowDefinition{}, err
	}

	if err := e.store.CreateDefinition(ctx, def); err != nil {
		return domain.WorkflowDefinition{}, err
	}
	return def, nil
}

// PublishVersion stores latest+1 of an existing workflow. The tenant is inherited from the latest version.
func (e *Engine) PublishVersion(ctx context.Context, tenantID, workflowID string, def domain.WorkflowDefinition) (domain.WorkflowDefinition, error) {
	workflowID = strings.TrimSpace(workflowID)
	if workflowID == "" {
		return domain.WorkflowDefinition{}, fmt.Errorf("%w: workflow_id is required", ErrInvalidRequest)
	}
	def = definition.Normalize(def)
	if def.WorkflowID == "" {
		def.WorkflowID = workflowID
	}
	if def.WorkflowID != workflowID {
		return domain.WorkflowDefinition{}, fmt.Errorf("%w: body workflow_id %q does not match path %q", ErrInvalidRequest, def.WorkflowID, workflowID)
	}

	for attempt := 0; ; attempt++ {
		latest, err := e.store.GetLatestDefinition(ctx, workflowID)
		if err != nil {
			return domain.WorkflowDefinition{}, err
		}
		if err := checkTenant(tenantID, latest.TenantID); err != nil {
			return domain.WorkflowDefinition{}, err
		}
		if def.TenantID != "" && def.TenantID != latest.TenantID {
			return domain.WorkflowDefinition{}, fmt.Errorf("%w: tenant_id %q does not match workflow tenant", ErrInvalidRequest, def.TenantID)
		}

		next := def
		next.TenantID = latest.TenantID
		next.Version = latest.Version + 1
		next.CreatedAt = e.now()
		if err := definition.Validate(next, e.eval).Err(); err != nil {
			return domain.WorkflowDefinition{}, err
		}

		err = e.store.CreateDefinition(ctx, next)
		if err == nil {
			return next, nil
		}
		if !errors.Is(err, ports.ErrAlreadyExists) || attempt >= publishRetries {
			return domain.WorkflowDefinition{}, err
		}
	}
}

// GetDefinition returns a specific version (0 => latest), subject to tenant visibility.
func (e *Engine) GetDefinition(ctx context.Context, tenantID, workflowID string, version int) (domain.WorkflowDefinition, error) {
	def, err := e.loadDefinition(ctx, workflowID, version)
	if err != nil {
		return domain.WorkflowDefinition{}, err
	}
	if err := checkTenant(tenantID, def.TenantID); err != nil {
		return domain.WorkflowDefinition{}, err
	}
	return def, nil
}

func (e *Engine) loadDefinition(ctx context.Context, workflowID string, version int) (domain.WorkflowDefinition, error) {
	if version < 0 {
		return domain.WorkflowDefinition{}, fmt.Errorf("%w: version must be >= 0", ErrInvalidRequest)
	}
	if version == 0 {
		return e.store.GetLatestDefinition(ctx, workflowID)
	}
	return e.store.GetDefinition(ctx, workflowID, version)
}

// ValidateDefinition normalizes and validates without persisting.
func (e *Engine) ValidateDefinition(_ context.Context, def domain.WorkflowDefinition) definition.Result {
	return definition.Validate(definition.Normalize(def), e.eval)
}

// ValidateExpression type-checks a single CEL guard expression.
func (e *Engine) ValidateExpression(_ context.Context, expr string) error {
	return e.eval.Check(expr)
}
