package engine

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/faizulg/workflow-engine/internal/domain"
)

func avail(t *testing.T, h *harness, id, actor string, roles []string, ctx map[string]any) AvailableTransitionsResult {
	t.Helper()
	res, err := h.eng.AvailableTransitions(bg, AvailableTransitionsRequest{InstanceID: id, Actor: Actor{ID: actor, Roles: roles}, EntityContext: ctx})
	require.NoError(t, err)
	require.NotNil(t, res.Items)
	return res
}

func itemIDs(items []AvailableTransition) []string {
	out := []string{}
	for _, it := range items {
		out = append(out, it.ID)
	}
	return out
}

func TestAvailableTransitions(t *testing.T) {
	cfg := domain.ApprovalConfig{Required: true, Strategy: domain.ApprovalQuorum, MinApprovals: 2, PreventSelfApproval: true}
	h, inst := setup(t, cfg, "doc.ok == true")
	id := inst.InstanceID

	_, err := h.eng.AvailableTransitions(bg, AvailableTransitionsRequest{InstanceID: id})
	require.ErrorIs(t, err, ErrInvalidRequest)
	_, err = h.eng.AvailableTransitions(bg, AvailableTransitionsRequest{InstanceID: id, Actor: Actor{ID: "x"}, EntityContext: map[string]any{"c": make(chan int)}})
	require.ErrorIs(t, err, ErrInvalidRequest)

	// guard false: approval still listed with REJECT only; non-approval send_back listed.
	res := avail(t, h, id, "c1", checker, nil)
	require.Equal(t, "review", res.CurrentState)
	require.Equal(t, domain.StatusActive, res.Status)
	require.Equal(t, int64(2), res.Version)
	require.Equal(t, []string{"approve", "send_back"}, itemIDs(res.Items))
	ap := res.Items[0]
	require.True(t, ap.RequiresApproval)
	require.False(t, ap.GuardPassed)
	require.Equal(t, domain.ApprovalQuorum, ap.Strategy)
	require.Equal(t, []domain.VoteDecision{domain.VoteReject}, ap.AllowedDecisions)
	require.Equal(t, "Done", ap.ToLabel)
	require.Equal(t, &ApprovalProgress{RoundKey: "review:approve:1:1", Strategy: domain.ApprovalQuorum, RequiredApprovals: 2, RemainingApprovals: 2}, ap.Approval)
	sb := res.Items[1]
	require.True(t, sb.GuardPassed)
	require.Equal(t, []domain.VoteDecision{}, sb.AllowedDecisions)
	require.Nil(t, sb.Approval)
	require.Equal(t, "Draft", sb.ToLabel)

	// request context is used for evaluation but not persisted.
	res = avail(t, h, id, "c1", checker, map[string]any{"doc": map[string]any{"ok": true}})
	require.True(t, res.Items[0].GuardPassed)
	require.Equal(t, []domain.VoteDecision{domain.VoteApprove, domain.VoteReject}, res.Items[0].AllowedDecisions)
	stored, err := h.eng.GetInstance(bg, "", id)
	require.NoError(t, err)
	require.Empty(t, stored.EntityContext)

	// role filtering and self-approval.
	require.Equal(t, []string{"touch"}, itemIDs(avail(t, h, id, "creator", maker, nil).Items))
	require.Equal(t, []string{}, itemIDs(avail(t, h, id, "creator", checker, nil).Items[:0]))
	require.Equal(t, []string{"send_back"}, itemIDs(avail(t, h, id, "creator", checker, nil).Items))
	require.Empty(t, avail(t, h, id, "x", []string{"nobody"}, nil).Items)

	// after voting, c1 no longer sees approve; c2 sees progress 1/2.
	h.mustExec(id, "approve", "c1", checker, "", map[string]any{"doc": map[string]any{"ok": true}})
	require.Equal(t, []string{"send_back"}, itemIDs(avail(t, h, id, "c1", checker, nil).Items))
	res = avail(t, h, id, "c2", []string{"lead"}, nil)
	require.Equal(t, []string{"approve"}, itemIDs(res.Items))
	require.Equal(t, 1, res.Items[0].Approval.ApproveCount)
	require.Equal(t, 1, res.Items[0].Approval.RemainingApprovals)
	require.Equal(t, domain.StatusPendingApproval, res.Status)

	// terminal => empty.
	h.mustExec(id, "approve", "c2", []string{"lead"}, "", nil)
	res = avail(t, h, id, "c3", checker, nil)
	require.Empty(t, res.Items)
	require.Equal(t, domain.StatusCompleted, res.Status)
}

func TestAvailableTransitionsGuardErrors(t *testing.T) {
	h := newHarness(t)
	def := testDef("wf", domain.ApprovalConfig{Required: true}, "boom")
	def.Transitions[2].GuardExpression = "boom" // send_back
	def.Transitions[3].GuardExpression = "false"
	h.mustCreateWF("", def)
	inst := h.mustInstance("", "wf", nil)
	h.mustExec(inst.InstanceID, "submit", "creator", maker, "", nil)

	res := avail(t, h, inst.InstanceID, "c1", []string{"checker", "maker"}, nil)
	require.Equal(t, []string{"approve"}, itemIDs(res.Items), "erroring/false non-approval guards are hidden")
	require.False(t, res.Items[0].GuardPassed)
	require.Equal(t, domain.ApprovalAnyOne, res.Items[0].Strategy)
	require.Equal(t, []domain.VoteDecision{domain.VoteReject}, res.Items[0].AllowedDecisions)
}
