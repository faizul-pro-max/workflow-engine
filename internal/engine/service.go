package engine

import (
	"context"

	"github.com/faizulg/workflow-engine/internal/definition"
	"github.com/faizulg/workflow-engine/internal/domain"
)

// Service is what the API layer depends on. tenantID "" means "no tenant scoping".
type Service interface {
	CreateWorkflow(ctx context.Context, tenantID string, def domain.WorkflowDefinition) (domain.WorkflowDefinition, error)
	PublishVersion(ctx context.Context, tenantID, workflowID string, def domain.WorkflowDefinition) (domain.WorkflowDefinition, error)
	GetDefinition(ctx context.Context, tenantID, workflowID string, version int) (domain.WorkflowDefinition, error) // 0 => latest
	ValidateDefinition(ctx context.Context, def domain.WorkflowDefinition) definition.Result
	ValidateExpression(ctx context.Context, expr string) error // nil or *rules.CompileError

	CreateInstance(ctx context.Context, req CreateInstanceRequest) (domain.WorkflowInstance, error)
	GetInstance(ctx context.Context, tenantID, instanceID string) (domain.WorkflowInstance, error)
	ListInstancesByEntity(ctx context.Context, tenantID, entityType, entityID string) ([]domain.WorkflowInstance, error)
	AvailableTransitions(ctx context.Context, req AvailableTransitionsRequest) (AvailableTransitionsResult, error)
	ExecuteTransition(ctx context.Context, req ExecuteTransitionRequest) (ExecuteTransitionResult, error)
	GetAuditTrail(ctx context.Context, tenantID, instanceID string) ([]domain.AuditEntry, error) // ErrNotFound if instance missing/invisible
}
