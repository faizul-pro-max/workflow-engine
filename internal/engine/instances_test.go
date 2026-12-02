package engine

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/faizulg/workflow-engine/internal/domain"
	"github.com/faizulg/workflow-engine/internal/ports"
)

func TestCreateInstance(t *testing.T) {
	h := newHarness(t)
	h.mustCreateWF("t1", testDef("wf", domain.ApprovalConfig{}, ""))
	inst, err := h.eng.CreateInstance(bg, CreateInstanceRequest{TenantID: "t1", WorkflowID: "wf", CreatedBy: "u1",
		EntityType: "doc", EntityID: "d1", EntityContext: map[string]any{"n": 3}})
	require.NoError(t, err)
	require.Regexp(t, `^inst_`, inst.InstanceID)
	require.Equal(t, int64(1), inst.Version)
	require.Equal(t, int64(0), inst.StateSeq)
	require.Equal(t, domain.StatusActive, inst.Status)
	require.Equal(t, "draft", inst.CurrentState)
	require.Equal(t, "t1", inst.TenantID)
	require.Equal(t, 1, inst.WorkflowVersion)
	require.Equal(t, 3.0, inst.EntityContext["n"])

	got, err := h.eng.GetInstance(bg, "t1", inst.InstanceID)
	require.NoError(t, err)
	require.Equal(t, inst.InstanceID, got.InstanceID)

	trail, err := h.eng.GetAuditTrail(bg, "t1", inst.InstanceID)
	require.NoError(t, err)
	require.Len(t, trail, 1)
	a := trail[0]
	require.Equal(t, domain.AuditActionCreated, a.Action)
	require.Equal(t, "draft", a.ToState)
	require.Equal(t, "", a.FromState)
	require.Equal(t, "ACTIVE", a.Outcome)
	require.Equal(t, "u1", a.ActorID)
	require.Regexp(t, `^evt_`, a.EventID)

	msgs := h.store.messages()
	require.Len(t, msgs, 1)
	m := msgs[0]
	require.Equal(t, domain.EventInstanceCreated, m.EventType)
	require.Equal(t, domain.OutboxPending, m.Status)
	require.Equal(t, domain.DefaultOutboxMaxAttempts, m.MaxAttempts)
	p := decodePayload(t, m)
	require.Equal(t, m.MessageID, p.EventID)
	require.Equal(t, domain.EventInstanceCreated, p.EventType)
	require.Nil(t, p.Transition)
	require.Equal(t, int64(1), p.Instance.Version)
	require.Equal(t, "t1", p.TenantID)
	require.Equal(t, "u1", p.Actor.ID)
}

func TestCreateInstanceErrorsAndPinning(t *testing.T) {
	h := newHarness(t)
	h.mustCreateWF("t1", testDef("wf", domain.ApprovalConfig{}, ""))
	_, err := h.eng.PublishVersion(bg, "t1", "wf", testDef("wf", domain.ApprovalConfig{}, ""))
	require.NoError(t, err)

	_, err = h.eng.CreateInstance(bg, CreateInstanceRequest{WorkflowID: "", CreatedBy: "u"})
	require.ErrorIs(t, err, ErrInvalidRequest)
	_, err = h.eng.CreateInstance(bg, CreateInstanceRequest{WorkflowID: "wf", CreatedBy: " "})
	require.ErrorIs(t, err, ErrInvalidRequest)
	_, err = h.eng.CreateInstance(bg, CreateInstanceRequest{WorkflowID: "nope", CreatedBy: "u"})
	require.ErrorIs(t, err, ports.ErrNotFound)
	_, err = h.eng.CreateInstance(bg, CreateInstanceRequest{TenantID: "t2", WorkflowID: "wf", CreatedBy: "u"})
	require.ErrorIs(t, err, ports.ErrNotFound)
	_, err = h.eng.CreateInstance(bg, CreateInstanceRequest{WorkflowID: "wf", CreatedBy: "u", EntityContext: map[string]any{"c": make(chan int)}})
	require.ErrorIs(t, err, ErrInvalidRequest)

	latest, err := h.eng.CreateInstance(bg, CreateInstanceRequest{WorkflowID: "wf", CreatedBy: "u"})
	require.NoError(t, err)
	require.Equal(t, 2, latest.WorkflowVersion)
	require.Equal(t, "t1", latest.TenantID, "tenant inherited from definition when caller has none")
	pinned, err := h.eng.CreateInstance(bg, CreateInstanceRequest{WorkflowID: "wf", WorkflowVersion: 1, CreatedBy: "u"})
	require.NoError(t, err)
	require.Equal(t, 1, pinned.WorkflowVersion)
}

func TestTenantIsolation(t *testing.T) {
	h := newHarness(t)
	h.mustCreateWF("t1", testDef("wf", domain.ApprovalConfig{Required: true}, ""))
	inst := h.mustInstance("t1", "wf", nil)

	_, err := h.eng.GetInstance(bg, "t2", inst.InstanceID)
	require.ErrorIs(t, err, ports.ErrNotFound)
	_, err = h.eng.GetAuditTrail(bg, "t2", inst.InstanceID)
	require.ErrorIs(t, err, ports.ErrNotFound)
	_, err = h.eng.GetAuditTrail(bg, "t1", "missing")
	require.ErrorIs(t, err, ports.ErrNotFound)
	_, err = h.eng.ExecuteTransition(bg, ExecuteTransitionRequest{TenantID: "t2", InstanceID: inst.InstanceID,
		TransitionID: "submit", Actor: Actor{ID: "creator", Roles: []string{"maker"}}})
	require.ErrorIs(t, err, ports.ErrNotFound)
	_, err = h.eng.AvailableTransitions(bg, AvailableTransitionsRequest{TenantID: "t2", InstanceID: inst.InstanceID,
		Actor: Actor{ID: "x", Roles: []string{"maker"}}})
	require.ErrorIs(t, err, ports.ErrNotFound)

	list, err := h.eng.ListInstancesByEntity(bg, "t2", "doc", "d1")
	require.NoError(t, err)
	require.NotNil(t, list)
	require.Empty(t, list)
	list, err = h.eng.ListInstancesByEntity(bg, "t1", "doc", "d1")
	require.NoError(t, err)
	require.Len(t, list, 1)
	list, err = h.eng.ListInstancesByEntity(bg, "", "doc", "d1")
	require.NoError(t, err)
	require.Len(t, list, 1)

	_, err = h.eng.GetInstance(bg, "", inst.InstanceID)
	require.NoError(t, err)
}
