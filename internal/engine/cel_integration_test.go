package engine

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/faizulg/workflow-engine/internal/domain"
	"github.com/faizulg/workflow-engine/internal/ports"
	"github.com/faizulg/workflow-engine/internal/rules"
)

// TestCustomsScenarioRealCEL runs the customs example end to end with the real CEL evaluator
// and validator (WP1) on the fake store.
func TestCustomsScenarioRealCEL(t *testing.T) {
	ev, err := rules.NewCELEvaluator()
	require.NoError(t, err)
	st := newFakeStore()
	clk := &stepClock{t: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	eng := New(st, ev, Options{Clock: clk.Now, RetryBaseDelay: time.Microsecond})

	def, err := eng.CreateWorkflow(bg, "", loadExample(t))
	require.NoError(t, err)

	inst, err := eng.CreateInstance(bg, CreateInstanceRequest{WorkflowID: def.WorkflowID, CreatedBy: "usr_maker",
		EntityContext: map[string]any{"doc": map[string]any{"has_invoice": true, "has_bol": false}}})
	require.NoError(t, err)
	id := inst.InstanceID
	run := func(tr, actor string, roles []string, dec domain.VoteDecision, ctx map[string]any) (ExecuteTransitionResult, error) {
		return eng.ExecuteTransition(bg, ExecuteTransitionRequest{InstanceID: id, TransitionID: tr,
			Actor: Actor{ID: actor, Roles: roles}, Decision: dec, EntityContext: ctx})
	}
	maker := []string{"agent_maker"}
	checker := []string{"compliance_checker"}

	_, err = run("tr_submit_review", "usr_maker", maker, "", nil)
	require.ErrorIs(t, err, ports.ErrGuardFailed)
	res, err := run("tr_submit_review", "usr_maker", maker, "", map[string]any{"doc": map[string]any{"has_bol": true}})
	require.NoError(t, err)
	require.Equal(t, "pending_check", res.Instance.CurrentState)

	// invoice.amount is missing: runtime error on execute (422 GUARD_EVALUATION_ERROR) ...
	_, err = run("tr_approve", "usr_c1", checker, "", nil)
	require.ErrorIs(t, err, rules.ErrEvaluation)
	// ... but simply "guard false" in available transitions (A12).
	av, err := eng.AvailableTransitions(bg, AvailableTransitionsRequest{InstanceID: id, Actor: Actor{ID: "usr_c1", Roles: checker}})
	require.NoError(t, err)
	require.Len(t, av.Items, 1)
	require.False(t, av.Items[0].GuardPassed)
	require.Equal(t, []domain.VoteDecision{domain.VoteReject}, av.Items[0].AllowedDecisions)

	_, err = run("tr_approve", "usr_c1", checker, "", map[string]any{"invoice": map[string]any{"amount": 250000}, "doc": map[string]any{"hs_verified": false}})
	require.ErrorIs(t, err, ports.ErrGuardFailed)
	res, err = run("tr_approve", "usr_c1", checker, "", map[string]any{"doc": map[string]any{"hs_verified": true}})
	require.NoError(t, err)
	require.Equal(t, OutcomeVoteRecorded, res.Outcome)
	res, err = run("tr_approve", "usr_c2", []string{"compliance_lead"}, domain.VoteApprove, nil)
	require.NoError(t, err)
	require.Equal(t, OutcomeTransitioned, res.Outcome)
	require.Equal(t, domain.StatusCompleted, res.Instance.Status)
	require.Equal(t, "approved", res.Instance.CurrentState)

	// The real validator rejects a bad guard on publish.
	bad := loadExample(t)
	bad.Transitions[0].GuardExpression = "doc.has_invoice ==="
	_, err = eng.PublishVersion(bg, "", def.WorkflowID, bad)
	require.Error(t, err)
	require.Error(t, eng.ValidateExpression(bg, "doc.has_invoice ==="))
	require.NoError(t, eng.ValidateExpression(bg, "doc.has_invoice == true"))
}
