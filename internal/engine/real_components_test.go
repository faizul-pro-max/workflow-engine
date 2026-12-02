package engine_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/faizulg/workflow-engine/internal/adapters/memory"
	"github.com/faizulg/workflow-engine/internal/domain"
	"github.com/faizulg/workflow-engine/internal/engine"
	"github.com/faizulg/workflow-engine/internal/ports"
	"github.com/faizulg/workflow-engine/internal/rules"
)

// Key scenarios against the real memory store (WP3) and the real CEL evaluator/validator (WP1).

func realEngine(t *testing.T, maxRetries int) (*engine.Engine, *memory.Store) {
	t.Helper()
	ev, err := rules.NewCELEvaluator()
	require.NoError(t, err)
	st := memory.New()
	require.NoError(t, st.Init(context.Background()))
	return engine.New(st, ev, engine.Options{MaxRetries: maxRetries, RetryBaseDelay: 100 * time.Microsecond}), st
}

func customsDef(t *testing.T) domain.WorkflowDefinition {
	t.Helper()
	b, err := os.ReadFile("../../examples/customs_clearance.json")
	require.NoError(t, err)
	var def domain.WorkflowDefinition
	require.NoError(t, json.Unmarshal(b, &def))
	return def
}

func TestRealComponentsCustomsQuorumFlow(t *testing.T) {
	ctx := context.Background()
	eng, st := realEngine(t, 0)
	def, err := eng.CreateWorkflow(ctx, "acme", customsDef(t))
	require.NoError(t, err)

	inst, err := eng.CreateInstance(ctx, engine.CreateInstanceRequest{TenantID: "acme", WorkflowID: def.WorkflowID,
		CreatedBy: "usr_maker", EntityType: "customs_declaration", EntityID: "CD-9",
		EntityContext: map[string]any{
			"doc":     map[string]any{"has_invoice": true, "has_bol": true, "hs_verified": false},
			"invoice": map[string]any{"amount": 250000},
		}})
	require.NoError(t, err)
	id := inst.InstanceID
	exec := func(tr, actor string, roles []string, dec domain.VoteDecision, c map[string]any) (engine.ExecuteTransitionResult, error) {
		return eng.ExecuteTransition(ctx, engine.ExecuteTransitionRequest{TenantID: "acme", InstanceID: id, TransitionID: tr,
			Actor: engine.Actor{ID: actor, Roles: roles}, Decision: dec, EntityContext: c})
	}

	res, err := exec("tr_submit_review", "usr_maker", []string{"agent_maker"}, "", nil)
	require.NoError(t, err)
	require.Equal(t, "pending_check", res.Instance.CurrentState)
	require.Equal(t, int64(1), res.Instance.StateSeq)

	_, err = exec("tr_approve", "usr_maker", []string{"compliance_checker"}, "", nil)
	require.ErrorIs(t, err, ports.ErrForbidden)
	_, err = exec("tr_approve", "usr_c1", []string{"compliance_checker"}, "", nil)
	require.ErrorIs(t, err, ports.ErrGuardFailed)

	res, err = exec("tr_approve", "usr_c1", []string{"compliance_checker"}, "", map[string]any{"doc": map[string]any{"hs_verified": true}})
	require.NoError(t, err)
	require.Equal(t, engine.OutcomeVoteRecorded, res.Outcome)
	require.Equal(t, domain.StatusPendingApproval, res.Instance.Status)
	require.Equal(t, 1, res.Approval.RemainingApprovals)

	_, err = exec("tr_approve", "usr_c1", []string{"compliance_checker"}, "", nil)
	require.ErrorIs(t, err, ports.ErrDuplicateVote)

	av, err := eng.AvailableTransitions(ctx, engine.AvailableTransitionsRequest{TenantID: "acme", InstanceID: id,
		Actor: engine.Actor{ID: "usr_c2", Roles: []string{"compliance_lead"}}})
	require.NoError(t, err)
	require.Len(t, av.Items, 1)
	require.True(t, av.Items[0].GuardPassed)
	require.Equal(t, 1, av.Items[0].Approval.ApproveCount)

	res, err = exec("tr_approve", "usr_c2", []string{"compliance_lead"}, domain.VoteApprove, nil)
	require.NoError(t, err)
	require.Equal(t, engine.OutcomeTransitioned, res.Outcome)
	require.Equal(t, "approved", res.Instance.CurrentState)
	require.Equal(t, domain.StatusCompleted, res.Instance.Status)
	require.Equal(t, int64(4), res.Instance.Version)
	require.Len(t, res.Instance.Votes, 2)

	got, err := eng.GetInstance(ctx, "acme", id)
	require.NoError(t, err)
	require.Equal(t, res.Instance.Version, got.Version)
	_, err = eng.GetInstance(ctx, "other", id)
	require.ErrorIs(t, err, ports.ErrNotFound)

	trail, err := eng.GetAuditTrail(ctx, "acme", id)
	require.NoError(t, err)
	actions := []string{}
	for _, a := range trail {
		actions = append(actions, a.Action)
	}
	require.Equal(t, []string{"CREATED", "TRANSITIONED", "VOTE_RECORDED", "TRANSITIONED"}, actions)

	// Outbox: one message per lifecycle event, each with event_id == message_id.
	msgs, err := st.ClaimPending(ctx, 100, time.Minute, time.Now().Add(time.Hour))
	require.NoError(t, err)
	require.Len(t, msgs, 4)
	for _, m := range msgs {
		var p domain.EventPayload
		require.NoError(t, json.Unmarshal(m.Payload, &p))
		require.Equal(t, m.MessageID, p.EventID)
		require.Equal(t, m.EventType, p.EventType)
		require.Equal(t, "acme", p.TenantID)
	}

	_, err = exec("tr_approve", "usr_c3", []string{"compliance_checker"}, "", nil)
	require.ErrorIs(t, err, ports.ErrInvalidState)
}

func TestRealComponentsConcurrentApprovers(t *testing.T) {
	ctx := context.Background()
	eng, _ := realEngine(t, 50)
	def := domain.WorkflowDefinition{
		WorkflowID: "wf_conc", InitialState: "draft",
		States: []domain.StateSpec{
			{ID: "draft", Label: "Draft", Type: domain.StateInitial},
			{ID: "review", Label: "Review", Type: domain.StateIntermediate},
			{ID: "done", Label: "Done", Type: domain.StateFinal},
		},
		Transitions: []domain.TransitionSpec{
			{ID: "submit", Name: "Submit", From: "draft", To: "review", AllowedRoles: []string{"maker"}},
			{ID: "approve", Name: "Approve", From: "review", To: "done", AllowedRoles: []string{"checker"},
				GuardExpression: "doc.amount <= 1000",
				ApprovalConfig:  domain.ApprovalConfig{Required: true, Strategy: domain.ApprovalQuorum, MinApprovals: 3, PreventSelfApproval: true}},
		},
	}
	_, err := eng.CreateWorkflow(ctx, "", def)
	require.NoError(t, err)
	inst, err := eng.CreateInstance(ctx, engine.CreateInstanceRequest{WorkflowID: "wf_conc", CreatedBy: "maker1",
		EntityContext: map[string]any{"doc": map[string]any{"amount": 10}}})
	require.NoError(t, err)
	_, err = eng.ExecuteTransition(ctx, engine.ExecuteTransitionRequest{InstanceID: inst.InstanceID, TransitionID: "submit",
		Actor: engine.Actor{ID: "maker1", Roles: []string{"maker"}}})
	require.NoError(t, err)

	const n = 20
	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		outcomes = map[engine.Outcome]int{}
		invalid  int
		other    []error
	)
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			res, err := eng.ExecuteTransition(ctx, engine.ExecuteTransitionRequest{InstanceID: inst.InstanceID, TransitionID: "approve",
				Actor: engine.Actor{ID: fmt.Sprintf("checker_%02d", i), Roles: []string{"checker"}}})
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				outcomes[res.Outcome]++
			case errors.Is(err, ports.ErrInvalidState):
				invalid++
			default:
				other = append(other, err)
			}
		}(i)
	}
	close(start)
	wg.Wait()
	require.Empty(t, other)
	require.Equal(t, 1, outcomes[engine.OutcomeTransitioned])
	require.Equal(t, 2, outcomes[engine.OutcomeVoteRecorded])
	require.Equal(t, n-3, invalid)

	final, err := eng.GetInstance(ctx, "", inst.InstanceID)
	require.NoError(t, err)
	require.Equal(t, "done", final.CurrentState)
	require.Equal(t, domain.StatusCompleted, final.Status)
	require.Len(t, final.Votes, 3)
	require.Equal(t, int64(5), final.Version)
}
