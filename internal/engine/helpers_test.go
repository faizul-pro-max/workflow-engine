package engine

import (
	"context"
	"encoding/json"
	"os"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/faizulg/workflow-engine/internal/domain"
)

var bg = context.Background()

// testDef: draft -> review (submit, non-approval) ; review -> done (approve, approval cfg) ;
// review -> draft (send_back, non-approval) ; review -> review (touch, self-loop non-approval).
func testDef(id string, cfg domain.ApprovalConfig, approveGuard string) domain.WorkflowDefinition {
	return domain.WorkflowDefinition{
		WorkflowID:   id,
		Name:         "test",
		InitialState: "draft",
		States: []domain.StateSpec{
			{ID: "draft", Label: "Draft", Type: domain.StateInitial},
			{ID: "review", Label: "In Review", Type: domain.StateIntermediate},
			{ID: "done", Label: "Done", Type: domain.StateFinal},
			{ID: "rejected", Label: "Rejected", Type: domain.StateFinal},
		},
		Transitions: []domain.TransitionSpec{
			{ID: "submit", Name: "Submit", From: "draft", To: "review", AllowedRoles: []string{"maker"}},
			{ID: "approve", Name: "Approve", From: "review", To: "done", AllowedRoles: []string{"checker", "lead"},
				GuardExpression: approveGuard, ApprovalConfig: cfg},
			{ID: "send_back", Name: "Send back", From: "review", To: "draft", AllowedRoles: []string{"checker"}},
			{ID: "touch", Name: "Touch", From: "review", To: "review", AllowedRoles: []string{"maker"}},
		},
	}
}

func (h *harness) mustCreateWF(tenant string, def domain.WorkflowDefinition) domain.WorkflowDefinition {
	h.t.Helper()
	out, err := h.eng.CreateWorkflow(bg, tenant, def)
	require.NoError(h.t, err)
	return out
}

func (h *harness) mustInstance(tenant, wf string, ctx map[string]any) domain.WorkflowInstance {
	h.t.Helper()
	inst, err := h.eng.CreateInstance(bg, CreateInstanceRequest{TenantID: tenant, WorkflowID: wf, CreatedBy: "creator",
		EntityType: "doc", EntityID: "d1", EntityContext: ctx})
	require.NoError(h.t, err)
	return inst
}

func (h *harness) exec(inst, tr, actor string, roles []string, dec domain.VoteDecision, ctx map[string]any) (ExecuteTransitionResult, error) {
	return h.eng.ExecuteTransition(bg, ExecuteTransitionRequest{InstanceID: inst, TransitionID: tr,
		Actor: Actor{ID: actor, Roles: roles}, Decision: dec, EntityContext: ctx})
}

func (h *harness) mustExec(inst, tr, actor string, roles []string, dec domain.VoteDecision, ctx map[string]any) ExecuteTransitionResult {
	h.t.Helper()
	res, err := h.exec(inst, tr, actor, roles, dec, ctx)
	require.NoError(h.t, err)
	return res
}

// seedDef stores def as version 1 directly, bypassing the validator, so the runtime behaviour
// for definitions the validator would reject (e.g. ALL with eligible_count 0) can be tested.
func (h *harness) seedDef(def domain.WorkflowDefinition) {
	h.t.Helper()
	def.Version = 1
	require.NoError(h.t, h.store.CreateDefinition(bg, def))
}

// setup creates a workflow with cfg and an instance moved to "review".
func setup(t *testing.T, cfg domain.ApprovalConfig, guard string) (*harness, domain.WorkflowInstance) {
	t.Helper()
	h := newHarness(t)
	h.seedDef(testDef("wf", cfg, guard))
	inst := h.mustInstance("", "wf", nil)
	res := h.mustExec(inst.InstanceID, "submit", "creator", []string{"maker"}, "", nil)
	require.Equal(t, "review", res.Instance.CurrentState)
	return h, res.Instance
}

func decodePayload(t *testing.T, m domain.OutboxMessage) domain.EventPayload {
	t.Helper()
	var p domain.EventPayload
	require.NoError(t, json.Unmarshal(m.Payload, &p))
	return p
}

func loadExample(t *testing.T) domain.WorkflowDefinition {
	t.Helper()
	b, err := os.ReadFile("../../examples/customs_clearance.json")
	require.NoError(t, err)
	var def domain.WorkflowDefinition
	require.NoError(t, json.Unmarshal(b, &def))
	return def
}
