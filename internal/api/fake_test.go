package api

import (
	"context"
	"sync"

	"github.com/faizulg/workflow-engine/internal/definition"
	"github.com/faizulg/workflow-engine/internal/domain"
	"github.com/faizulg/workflow-engine/internal/engine"
)

// call records the arguments of the last Service call.
type call struct {
	Method       string
	TenantID     string
	WorkflowID   string
	Version      int
	InstanceID   string
	EntityType   string
	EntityID     string
	Expression   string
	Definition   domain.WorkflowDefinition
	Create       engine.CreateInstanceRequest
	Available    engine.AvailableTransitionsRequest
	Execute      engine.ExecuteTransitionRequest
	ValidatedDef domain.WorkflowDefinition
}

// fakeService is a hand-written engine.Service. err (when set) is returned by every
// method that can fail; otherwise canned results are returned.
type fakeService struct {
	mu   sync.Mutex
	last call
	err  error

	def        domain.WorkflowDefinition
	inst       domain.WorkflowInstance
	list       []domain.WorkflowInstance
	audit      []domain.AuditEntry
	available  engine.AvailableTransitionsResult
	execute    engine.ExecuteTransitionResult
	validation definition.Result
	exprErr    error
	panicOn    string
}

var _ engine.Service = (*fakeService)(nil)

func (f *fakeService) record(c call) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.panicOn == c.Method {
		panic("boom")
	}
	f.last = c
}

func (f *fakeService) Last() call {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.last
}

func (f *fakeService) CreateWorkflow(_ context.Context, tenantID string, def domain.WorkflowDefinition) (domain.WorkflowDefinition, error) {
	f.record(call{Method: "CreateWorkflow", TenantID: tenantID, Definition: def})
	if f.err != nil {
		return domain.WorkflowDefinition{}, f.err
	}
	def.Version = 1
	def.TenantID = tenantID
	return def, nil
}

func (f *fakeService) PublishVersion(_ context.Context, tenantID, workflowID string, def domain.WorkflowDefinition) (domain.WorkflowDefinition, error) {
	f.record(call{Method: "PublishVersion", TenantID: tenantID, WorkflowID: workflowID, Definition: def})
	if f.err != nil {
		return domain.WorkflowDefinition{}, f.err
	}
	def.Version = 2
	return def, nil
}

func (f *fakeService) GetDefinition(_ context.Context, tenantID, workflowID string, version int) (domain.WorkflowDefinition, error) {
	f.record(call{Method: "GetDefinition", TenantID: tenantID, WorkflowID: workflowID, Version: version})
	if f.err != nil {
		return domain.WorkflowDefinition{}, f.err
	}
	return f.def, nil
}

func (f *fakeService) ValidateDefinition(_ context.Context, def domain.WorkflowDefinition) definition.Result {
	f.record(call{Method: "ValidateDefinition", ValidatedDef: def})
	return f.validation
}

func (f *fakeService) ValidateExpression(_ context.Context, expr string) error {
	f.record(call{Method: "ValidateExpression", Expression: expr})
	return f.exprErr
}

func (f *fakeService) CreateInstance(_ context.Context, req engine.CreateInstanceRequest) (domain.WorkflowInstance, error) {
	f.record(call{Method: "CreateInstance", Create: req})
	if f.err != nil {
		return domain.WorkflowInstance{}, f.err
	}
	return f.inst, nil
}

func (f *fakeService) GetInstance(_ context.Context, tenantID, instanceID string) (domain.WorkflowInstance, error) {
	f.record(call{Method: "GetInstance", TenantID: tenantID, InstanceID: instanceID})
	if f.err != nil {
		return domain.WorkflowInstance{}, f.err
	}
	return f.inst, nil
}

func (f *fakeService) ListInstancesByEntity(_ context.Context, tenantID, entityType, entityID string) ([]domain.WorkflowInstance, error) {
	f.record(call{Method: "ListInstancesByEntity", TenantID: tenantID, EntityType: entityType, EntityID: entityID})
	if f.err != nil {
		return nil, f.err
	}
	return f.list, nil
}

func (f *fakeService) AvailableTransitions(_ context.Context, req engine.AvailableTransitionsRequest) (engine.AvailableTransitionsResult, error) {
	f.record(call{Method: "AvailableTransitions", Available: req})
	if f.err != nil {
		return engine.AvailableTransitionsResult{}, f.err
	}
	return f.available, nil
}

func (f *fakeService) ExecuteTransition(_ context.Context, req engine.ExecuteTransitionRequest) (engine.ExecuteTransitionResult, error) {
	f.record(call{Method: "ExecuteTransition", Execute: req})
	if f.err != nil {
		return engine.ExecuteTransitionResult{}, f.err
	}
	return f.execute, nil
}

func (f *fakeService) GetAuditTrail(_ context.Context, tenantID, instanceID string) ([]domain.AuditEntry, error) {
	f.record(call{Method: "GetAuditTrail", TenantID: tenantID, InstanceID: instanceID})
	if f.err != nil {
		return nil, f.err
	}
	return f.audit, nil
}
