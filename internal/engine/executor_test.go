package engine

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/faizulg/workflow-engine/internal/domain"
	"github.com/faizulg/workflow-engine/internal/ports"
	"github.com/faizulg/workflow-engine/internal/rules"
)

var (
	checker = []string{"checker"}
	maker   = []string{"maker"}
)

func TestExecuteNonApprovalTransition(t *testing.T) {
	h := newHarness(t)
	h.mustCreateWF("", testDef("wf", domain.ApprovalConfig{}, ""))
	inst := h.mustInstance("", "wf", map[string]any{"doc": map[string]any{"a": 1}})

	res := h.mustExec(inst.InstanceID, "submit", "creator", maker, "", map[string]any{"doc": map[string]any{"b": 2}})
	require.Equal(t, OutcomeTransitioned, res.Outcome)
	require.Nil(t, res.Vote)
	require.Nil(t, res.Approval)
	got := res.Instance
	require.Equal(t, "review", got.CurrentState)
	require.Equal(t, domain.StatusActive, got.Status)
	require.Equal(t, int64(2), got.Version)
	require.Equal(t, int64(1), got.StateSeq)
	require.Equal(t, map[string]any{"doc": map[string]any{"a": 1.0, "b": 2.0}}, got.EntityContext, "deep merge persisted")

	// self-loop still bumps state_seq
	res = h.mustExec(inst.InstanceID, "touch", "creator", maker, domain.VoteApprove, nil)
	require.Equal(t, "review", res.Instance.CurrentState)
	require.Equal(t, int64(2), res.Instance.StateSeq)

	trail, err := h.eng.GetAuditTrail(bg, "", inst.InstanceID)
	require.NoError(t, err)
	require.Len(t, trail, 3)
	require.Equal(t, domain.AuditActionTransitioned, trail[1].Action)
	require.Equal(t, "draft", trail[1].FromState)
	require.Equal(t, "review", trail[1].ToState)
	require.Equal(t, "submit", trail[1].TransitionID)
	require.Equal(t, "ACTIVE", trail[1].Outcome)

	msgs := h.store.messages()
	require.Len(t, msgs, 3)
	p := decodePayload(t, msgs[1])
	require.Equal(t, domain.EventTransitionCompleted, p.EventType)
	require.Equal(t, msgs[1].MessageID, p.EventID)
	require.Equal(t, int64(2), p.Instance.Version)
	require.Equal(t, "review", p.Instance.CurrentState)
	require.Equal(t, &domain.EventTransition{ID: "submit", Name: "Submit", From: "draft", To: "review"}, p.Transition)
	require.Equal(t, domain.EventActor{ID: "creator", Roles: maker}, p.Actor)
	require.Nil(t, p.Vote)
	require.Nil(t, p.Approval)
	require.Nil(t, p.PostAction)

	// non-approval to FINAL completes; afterwards everything is InvalidState.
	h2, inst2 := setup(t, domain.ApprovalConfig{}, "")
	res = h2.mustExec(inst2.InstanceID, "approve", "c1", checker, "", nil)
	require.Equal(t, domain.StatusCompleted, res.Instance.Status)
	_, err = h2.exec(inst2.InstanceID, "approve", "c2", checker, "", nil)
	require.ErrorIs(t, err, ports.ErrInvalidState)
}

func TestExecuteErrors(t *testing.T) {
	quorum2 := domain.ApprovalConfig{Required: true, Strategy: domain.ApprovalQuorum, MinApprovals: 2, PreventSelfApproval: true}
	tests := []struct {
		name     string
		cfg      domain.ApprovalConfig
		guard    string
		tr       string
		actor    string
		roles    []string
		decision domain.VoteDecision
		ctx      map[string]any
		want     error
	}{
		{"missing actor", quorum2, "", "approve", "", checker, "", nil, ErrInvalidRequest},
		{"bad decision", quorum2, "", "approve", "c1", checker, "MAYBE", nil, ErrInvalidRequest},
		{"bad context", quorum2, "", "approve", "c1", checker, "", map[string]any{"c": make(chan int)}, ErrInvalidRequest},
		{"unknown transition", quorum2, "", "nope", "c1", checker, "", nil, ports.ErrInvalidState},
		{"wrong state", quorum2, "", "submit", "creator", maker, "", nil, ports.ErrInvalidState},
		{"wrong role", quorum2, "", "approve", "c1", maker, "", nil, ports.ErrForbidden},
		{"no roles", quorum2, "", "approve", "c1", nil, "", nil, ports.ErrForbidden},
		{"self approval", quorum2, "", "approve", "creator", checker, "", nil, ports.ErrForbidden},
		{"self approval reject", quorum2, "", "approve", "creator", checker, domain.VoteReject, nil, ports.ErrForbidden},
		{"reject on non-approval", quorum2, "", "send_back", "c1", checker, domain.VoteReject, nil, ErrInvalidRequest},
		{"guard false", quorum2, "false", "approve", "c1", checker, "", nil, ports.ErrGuardFailed},
		{"guard false ctx", quorum2, "doc.ok == true", "approve", "c1", checker, "", map[string]any{"doc": map[string]any{"ok": false}}, ports.ErrGuardFailed},
		{"guard runtime error", quorum2, "boom", "approve", "c1", checker, domain.VoteApprove, nil, rules.ErrEvaluation},
		{"guard compile error", quorum2, "bad syntax", "approve", "c1", checker, "", nil, rules.ErrCompile},
		{"missing instance", quorum2, "", "approve", "c1", checker, "", nil, ports.ErrNotFound},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h, inst := setup(t, tc.cfg, tc.guard)
			id := inst.InstanceID
			if tc.name == "missing instance" {
				id = "inst_missing"
			}
			before := h.store.commitCalls.Load()
			_, err := h.exec(id, tc.tr, tc.actor, tc.roles, tc.decision, tc.ctx)
			require.ErrorIs(t, err, tc.want)
			require.Equal(t, before, h.store.commitCalls.Load(), "nothing committed")
		})
	}
}

func TestQuorumStrategies(t *testing.T) {
	tests := []struct {
		name      string
		cfg       domain.ApprovalConfig
		approvals int // approvals cast; the last one is expected to transition unless never
		never     bool
		required  int
	}{
		{"ANY_ONE", domain.ApprovalConfig{Required: true, Strategy: domain.ApprovalAnyOne}, 1, false, 1},
		{"empty strategy => ANY_ONE", domain.ApprovalConfig{Required: true}, 1, false, 1},
		{"QUORUM 2", domain.ApprovalConfig{Required: true, Strategy: domain.ApprovalQuorum, MinApprovals: 2}, 2, false, 2},
		{"QUORUM 0 => 1", domain.ApprovalConfig{Required: true, Strategy: domain.ApprovalQuorum}, 1, false, 1},
		{"QUORUM 3", domain.ApprovalConfig{Required: true, Strategy: domain.ApprovalQuorum, MinApprovals: 3}, 3, false, 3},
		{"ALL 3", domain.ApprovalConfig{Required: true, Strategy: domain.ApprovalAll, EligibleCount: 3}, 3, false, 3},
		{"ALL 0 never met", domain.ApprovalConfig{Required: true, Strategy: domain.ApprovalAll}, 4, true, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h, inst := setup(t, tc.cfg, "")
			wantStrategy := tc.cfg.Strategy
			if wantStrategy == "" {
				wantStrategy = domain.ApprovalAnyOne
			}
			for i := 1; i <= tc.approvals; i++ {
				actor := []string{"a1", "a2", "a3", "a4"}[i-1]
				res := h.mustExec(inst.InstanceID, "approve", actor, checker, "", nil)
				require.NotNil(t, res.Vote)
				require.Equal(t, domain.VoteApprove, res.Vote.Decision)
				require.Equal(t, i, res.Approval.ApproveCount)
				require.Equal(t, tc.required, res.Approval.RequiredApprovals)
				require.Equal(t, wantStrategy, res.Approval.Strategy)
				require.Equal(t, domain.RoundKey("review", "approve", 1, 1), res.Approval.RoundKey)
				require.Len(t, res.Instance.Votes, i)
				if i == tc.approvals && !tc.never {
					require.Equal(t, OutcomeTransitioned, res.Outcome)
					require.Equal(t, "done", res.Instance.CurrentState)
					require.Equal(t, domain.StatusCompleted, res.Instance.Status)
					require.Equal(t, 0, res.Approval.RemainingApprovals)
				} else {
					require.Equal(t, OutcomeVoteRecorded, res.Outcome)
					require.Equal(t, "review", res.Instance.CurrentState)
					require.Equal(t, domain.StatusPendingApproval, res.Instance.Status)
					require.Equal(t, int64(1), res.Instance.StateSeq)
					if !tc.never {
						require.Equal(t, tc.required-i, res.Approval.RemainingApprovals)
					}
				}
			}
			// The TRANSITIONED audit entry carries the vote details.
			trail, err := h.eng.GetAuditTrail(bg, "", inst.InstanceID)
			require.NoError(t, err)
			last := trail[len(trail)-1]
			require.Equal(t, "APPROVE", last.Details["decision"])
			require.NotEmpty(t, last.Details["vote_id"])
			require.Equal(t, float64(tc.approvals), last.Details["approve_count"])
			if tc.never {
				require.Equal(t, domain.AuditActionVoteRecorded, last.Action)
			} else {
				require.Equal(t, domain.AuditActionTransitioned, last.Action)
				require.Equal(t, "COMPLETED", last.Outcome)
			}
		})
	}
}

func TestQuorumNeedsDistinctApprovers(t *testing.T) {
	h, inst := setup(t, domain.ApprovalConfig{Required: true, Strategy: domain.ApprovalQuorum, MinApprovals: 2}, "")
	res := h.mustExec(inst.InstanceID, "approve", "c1", checker, "", nil)
	require.Equal(t, OutcomeVoteRecorded, res.Outcome)
	_, err := h.exec(inst.InstanceID, "approve", "c1", []string{"lead"}, domain.VoteApprove, nil)
	require.ErrorIs(t, err, ports.ErrDuplicateVote)
	_, err = h.exec(inst.InstanceID, "approve", "c1", checker, domain.VoteReject, nil)
	require.ErrorIs(t, err, ports.ErrDuplicateVote)
	res = h.mustExec(inst.InstanceID, "approve", "c2", []string{"lead"}, "", nil)
	require.Equal(t, OutcomeTransitioned, res.Outcome)
}

func TestDuplicateVoteFromStore(t *testing.T) {
	// The store's unique constraint is the last line of defence: simulate a racing duplicate that
	// the engine did not see by hiding votes from the engine's view.
	h, inst := setup(t, domain.ApprovalConfig{Required: true, Strategy: domain.ApprovalQuorum, MinApprovals: 3}, "")
	h.mustExec(inst.InstanceID, "approve", "c1", checker, "", nil)
	cur, err := h.store.GetInstance(bg, inst.InstanceID)
	require.NoError(t, err)
	cur.Votes = nil
	cmd, _, err := h.eng.buildCommit(mustDef(t, h), cur, mustTr(t, h, "approve"), ExecuteTransitionRequest{Actor: Actor{ID: "c1", Roles: checker}}, domain.VoteApprove, nil)
	require.NoError(t, err)
	_, err = h.store.CommitTransition(bg, cmd)
	require.ErrorIs(t, err, ports.ErrDuplicateVote)
}

func mustDef(t *testing.T, h *harness) domain.WorkflowDefinition {
	d, err := h.store.GetDefinition(bg, "wf", 1)
	require.NoError(t, err)
	return d
}

func mustTr(t *testing.T, h *harness, id string) domain.TransitionSpec {
	tr, ok := mustDef(t, h).FindTransition(id)
	require.True(t, ok)
	return tr
}

func TestReject(t *testing.T) {
	tests := []struct {
		name        string
		rejectState string
		wantState   string
		wantSeq     int64
	}{
		{"with reject_state", "rejected", "rejected", 2},
		{"without reject_state", "", "review", 1},
		{"reject_state == from", "review", "review", 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg := domain.ApprovalConfig{Required: true, Strategy: domain.ApprovalQuorum, MinApprovals: 2, RejectState: tc.rejectState}
			// guard is false: a REJECT must still succeed (A3).
			h, inst := setup(t, cfg, "false")
			_, err := h.exec(inst.InstanceID, "approve", "c1", checker, "", nil)
			require.ErrorIs(t, err, ports.ErrGuardFailed)

			calls := h.eval.calls.Load()
			res := h.mustExec(inst.InstanceID, "approve", "c1", checker, domain.VoteReject, nil)
			require.Equal(t, calls, h.eval.calls.Load(), "guard skipped for REJECT")
			require.Equal(t, OutcomeRejected, res.Outcome)
			require.Equal(t, domain.StatusRejected, res.Instance.Status)
			require.Equal(t, tc.wantState, res.Instance.CurrentState)
			require.Equal(t, tc.wantSeq, res.Instance.StateSeq)
			require.Equal(t, domain.VoteReject, res.Vote.Decision)
			require.Equal(t, 0, res.Approval.ApproveCount)

			trail, err := h.eng.GetAuditTrail(bg, "", inst.InstanceID)
			require.NoError(t, err)
			last := trail[len(trail)-1]
			require.Equal(t, domain.AuditActionRejected, last.Action)
			require.Equal(t, "REJECTED", last.Outcome)
			require.Equal(t, tc.wantState, last.ToState)

			msgs := h.store.messages()
			m := msgs[len(msgs)-1]
			require.Equal(t, domain.EventTransitionRejected, m.EventType)
			p := decodePayload(t, m)
			require.Equal(t, tc.wantState, p.Transition.To)
			require.Equal(t, domain.StatusRejected, p.Instance.Status)
			require.Equal(t, domain.VoteReject, p.Vote.Decision)

			_, err = h.exec(inst.InstanceID, "approve", "c2", checker, "", nil)
			require.ErrorIs(t, err, ports.ErrInvalidState)
		})
	}
}

func TestRejectAfterApprovalEndsRound(t *testing.T) {
	h, inst := setup(t, domain.ApprovalConfig{Required: true, Strategy: domain.ApprovalAll, EligibleCount: 3}, "")
	h.mustExec(inst.InstanceID, "approve", "c1", checker, "", nil)
	res := h.mustExec(inst.InstanceID, "approve", "c2", checker, domain.VoteReject, map[string]any{"reason": "x"})
	require.Equal(t, OutcomeRejected, res.Outcome)
	require.Equal(t, 1, res.Approval.ApproveCount)
	require.Equal(t, "x", res.Instance.EntityContext["reason"], "context persisted on reject")
}

func TestRoundResetOnReentry(t *testing.T) {
	h, inst := setup(t, domain.ApprovalConfig{Required: true, Strategy: domain.ApprovalQuorum, MinApprovals: 2}, "")
	id := inst.InstanceID
	r1 := h.mustExec(id, "approve", "c1", checker, "", nil)
	require.Equal(t, "review:approve:1:1", r1.Approval.RoundKey)

	// send back (abandons the round), then resubmit.
	res := h.mustExec(id, "send_back", "c2", checker, "", nil)
	require.Equal(t, "draft", res.Instance.CurrentState)
	require.Equal(t, domain.StatusActive, res.Instance.Status)
	res = h.mustExec(id, "submit", "creator", maker, "", nil)
	require.Equal(t, int64(3), res.Instance.StateSeq)

	// c1 can vote again and the old vote no longer counts.
	r2 := h.mustExec(id, "approve", "c1", checker, "", nil)
	require.Equal(t, OutcomeVoteRecorded, r2.Outcome)
	require.Equal(t, "review:approve:1:3", r2.Approval.RoundKey)
	require.Equal(t, 1, r2.Approval.ApproveCount)
	require.Len(t, r2.Instance.Votes, 2, "old votes stay in history")
	r3 := h.mustExec(id, "approve", "c3", checker, "", nil)
	require.Equal(t, OutcomeTransitioned, r3.Outcome)
}

func TestVersionPinning(t *testing.T) {
	h := newHarness(t)
	h.mustCreateWF("", testDef("wf", domain.ApprovalConfig{Required: true, Strategy: domain.ApprovalQuorum, MinApprovals: 2}, ""))
	inst := h.mustInstance("", "wf", nil)
	_, err := h.eng.PublishVersion(bg, "", "wf", testDef("wf", domain.ApprovalConfig{Required: true}, "false"))
	require.NoError(t, err)

	h.mustExec(inst.InstanceID, "submit", "creator", maker, "", nil)
	res := h.mustExec(inst.InstanceID, "approve", "c1", checker, "", nil)
	require.Equal(t, OutcomeVoteRecorded, res.Outcome, "still v1 quorum 2, v1 guard")
	require.Equal(t, 1, res.Instance.WorkflowVersion)
}

func TestRetryOnVersionConflict(t *testing.T) {
	tests := []struct {
		conflicts int64
		wantErr   bool
	}{{0, false}, {1, false}, {5, false}, {6, true}}
	for _, tc := range tests {
		h, inst := setup(t, domain.ApprovalConfig{}, "")
		h.store.commitConflicts.Store(tc.conflicts)
		before := h.store.commitCalls.Load()
		_, err := h.exec(inst.InstanceID, "approve", "c1", checker, "", nil)
		if tc.wantErr {
			require.ErrorIs(t, err, ports.ErrVersionConflict)
			require.Equal(t, int64(6), h.store.commitCalls.Load()-before)
			continue
		}
		require.NoError(t, err, "conflicts=%d", tc.conflicts)
		require.Equal(t, tc.conflicts+1, h.store.commitCalls.Load()-before)
	}
}

func TestRetryRespectsContextCancel(t *testing.T) {
	h, inst := setup(t, domain.ApprovalConfig{}, "")
	h.eng.opts.RetryBaseDelay = time.Hour
	h.store.commitConflicts.Store(1)
	ctx, cancel := context.WithTimeout(bg, 20*time.Millisecond)
	defer cancel()
	_, err := h.eng.ExecuteTransition(ctx, ExecuteTransitionRequest{InstanceID: inst.InstanceID, TransitionID: "approve",
		Actor: Actor{ID: "c1", Roles: checker}})
	require.ErrorIs(t, err, context.DeadlineExceeded)
}

func TestBackoffBounded(t *testing.T) {
	e := New(newFakeStore(), &fakeEvaluator{}, Options{RetryBaseDelay: time.Millisecond})
	for _, a := range []int{0, 1, 8, 50, 1000} {
		d := e.backoff(a)
		require.Greater(t, d, time.Duration(0))
		require.Less(t, d, time.Millisecond<<maxBackoffShift+time.Millisecond)
	}
}

func TestConcurrentApprovers(t *testing.T) {
	h := newHarness(t, func(o *Options) { o.MaxRetries = 50 })
	h.mustCreateWF("", testDef("wf", domain.ApprovalConfig{Required: true, Strategy: domain.ApprovalQuorum, MinApprovals: 3}, ""))
	inst := h.mustInstance("", "wf", nil)
	h.mustExec(inst.InstanceID, "submit", "creator", maker, "", nil)

	const n = 20
	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		outcomes = map[Outcome]int{}
		invalid  int
		other    []error
	)
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			res, err := h.exec(inst.InstanceID, "approve", "approver_"+string(rune('a'+i)), checker, "", map[string]any{"by": i})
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
	require.Equal(t, 1, outcomes[OutcomeTransitioned])
	require.Equal(t, 2, outcomes[OutcomeVoteRecorded])
	require.Equal(t, n-3, invalid)

	final, err := h.eng.GetInstance(bg, "", inst.InstanceID)
	require.NoError(t, err)
	require.Equal(t, "done", final.CurrentState)
	require.Equal(t, domain.StatusCompleted, final.Status)
	require.Len(t, final.Votes, 3)
	require.Equal(t, int64(5), final.Version)
	trail, err := h.eng.GetAuditTrail(bg, "", inst.InstanceID)
	require.NoError(t, err)
	require.Len(t, trail, 5)
}

func TestConcurrentDuplicateVoter(t *testing.T) {
	// The same actor racing against itself: exactly one vote is recorded.
	h := newHarness(t, func(o *Options) { o.MaxRetries = 50 })
	h.mustCreateWF("", testDef("wf", domain.ApprovalConfig{Required: true, Strategy: domain.ApprovalQuorum, MinApprovals: 3}, ""))
	inst := h.mustInstance("", "wf", nil)
	h.mustExec(inst.InstanceID, "submit", "creator", maker, "", nil)
	var wg sync.WaitGroup
	errs := make(chan error, 10)
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := h.exec(inst.InstanceID, "approve", "same", checker, "", nil)
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	ok := 0
	for err := range errs {
		if err == nil {
			ok++
			continue
		}
		require.ErrorIs(t, err, ports.ErrDuplicateVote)
	}
	require.Equal(t, 1, ok)
}

func TestPostActionDedupe(t *testing.T) {
	h := newHarness(t)
	def := testDef("wf", domain.ApprovalConfig{Required: true, Strategy: domain.ApprovalQuorum, MinApprovals: 2}, "")
	pas := []domain.PostActionSpec{
		{Type: domain.PostActionWebhook},                                          // default target == lifecycle: no extra
		{Type: domain.PostActionWebhook, Target: domain.EventTransitionCompleted}, // dup
		{Type: domain.PostActionEvent, Target: "erp.sync"},                        // extra
		{Type: domain.PostActionWebhook, Target: "erp.sync"},                      // dup of previous
		{Type: "UNKNOWN", Target: "ignored"},                                      // ignored
		{Type: domain.PostActionWebhook, Target: "notify", Config: map[string]any{"k": "v"}},
	}
	def.Transitions[0].PostActions = pas
	def.Transitions[1].PostActions = pas
	h.seedDef(def) // the validator rejects the UNKNOWN post-action type
	inst := h.mustInstance("", "wf", nil)

	count := func() int { return len(h.store.messages()) }
	before := count()
	h.mustExec(inst.InstanceID, "submit", "creator", maker, "", nil)
	msgs := h.store.messages()[before:]
	require.Len(t, msgs, 3)
	require.Equal(t, domain.EventTransitionCompleted, msgs[0].EventType)
	require.Equal(t, "erp.sync", msgs[1].EventType)
	require.Equal(t, "notify", msgs[2].EventType)
	p0 := decodePayload(t, msgs[0])
	require.Nil(t, p0.PostAction)
	p1 := decodePayload(t, msgs[1])
	require.Equal(t, "erp.sync", p1.EventType)
	require.Equal(t, msgs[1].MessageID, p1.EventID)
	require.Equal(t, &domain.PostActionSpec{Type: domain.PostActionEvent, Target: "erp.sync"}, p1.PostAction)
	p2 := decodePayload(t, msgs[2])
	require.Equal(t, map[string]any{"k": "v"}, p2.PostAction.Config)
	require.Equal(t, p0.Instance, p1.Instance)

	// vote-only commit: no post-action messages.
	before = count()
	h.mustExec(inst.InstanceID, "approve", "c1", checker, "", nil)
	msgs = h.store.messages()[before:]
	require.Len(t, msgs, 1)
	require.Equal(t, domain.EventVoteRecorded, msgs[0].EventType)
	pv := decodePayload(t, msgs[0])
	require.Equal(t, &domain.EventApproval{Strategy: domain.ApprovalQuorum, ApproveCount: 1, RequiredApprovals: 2, RemainingApprovals: 1}, pv.Approval)
	require.Equal(t, domain.StatusPendingApproval, pv.Instance.Status)

	// quorum met: lifecycle + extras.
	before = count()
	h.mustExec(inst.InstanceID, "approve", "c2", checker, "", nil)
	require.Len(t, h.store.messages()[before:], 3)
}

func TestOutboxMessageFields(t *testing.T) {
	h, inst := setup(t, domain.ApprovalConfig{Required: true, Strategy: domain.ApprovalQuorum, MinApprovals: 2}, "")
	res := h.mustExec(inst.InstanceID, "approve", "c1", checker, "", nil)
	msgs := h.store.messages()
	m := msgs[len(msgs)-1]
	require.Regexp(t, `^msg_`, m.MessageID)
	require.Equal(t, inst.InstanceID, m.InstanceID)
	require.Equal(t, domain.OutboxPending, m.Status)
	require.Zero(t, m.Attempts)
	require.Equal(t, domain.DefaultOutboxMaxAttempts, m.MaxAttempts)
	require.True(t, m.NextRetryAt.Equal(m.CreatedAt))
	require.True(t, m.CreatedAt.Equal(m.UpdatedAt))
	require.Zero(t, m.CreatedAt.Nanosecond()%int(time.Millisecond))

	p := decodePayload(t, m)
	require.Equal(t, domain.EventVoteRecorded, p.EventType)
	require.Equal(t, res.Instance.Version, p.Instance.Version)
	require.Equal(t, res.Vote.VoteID, p.Vote.VoteID)
	require.Equal(t, res.Vote.RoundKey, p.Vote.RoundKey)
	require.True(t, p.OccurredAt.Equal(res.Vote.VotedAt))
	require.Regexp(t, `^vote_`, res.Vote.VoteID)
	require.Equal(t, "review", res.Vote.FromState)
	require.Equal(t, "approve", res.Vote.TransitionID)
	require.Equal(t, checker, res.Vote.Roles)
}

func TestCustomsScenario(t *testing.T) {
	h := newHarness(t)
	def := h.mustCreateWF("", loadExample(t))
	require.Equal(t, 1, def.Version)

	inst, err := h.eng.CreateInstance(bg, CreateInstanceRequest{WorkflowID: def.WorkflowID, CreatedBy: "usr_maker",
		EntityType: "customs_declaration", EntityID: "CD-1",
		EntityContext: map[string]any{"doc": map[string]any{"has_invoice": true, "has_bol": false}, "invoice": map[string]any{"amount": 250000}}})
	require.NoError(t, err)
	id := inst.InstanceID
	maker := []string{"agent_maker"}

	_, err = h.exec(id, "tr_submit_review", "usr_maker", maker, "", nil)
	require.ErrorIs(t, err, ports.ErrGuardFailed)
	res := h.mustExec(id, "tr_submit_review", "usr_maker", maker, "", map[string]any{"doc": map[string]any{"has_bol": true}})
	require.Equal(t, "pending_check", res.Instance.CurrentState)

	// maker cannot approve their own (self-approval + role)
	_, err = h.exec(id, "tr_approve", "usr_maker", []string{"compliance_checker"}, "", nil)
	require.ErrorIs(t, err, ports.ErrForbidden)
	// amount > 100000 and hs not verified => guard fails
	_, err = h.exec(id, "tr_approve", "usr_c1", []string{"compliance_checker"}, "", nil)
	require.ErrorIs(t, err, ports.ErrGuardFailed)

	res = h.mustExec(id, "tr_approve", "usr_c1", []string{"compliance_checker"}, "", map[string]any{"doc": map[string]any{"hs_verified": true}})
	require.Equal(t, OutcomeVoteRecorded, res.Outcome)
	require.Equal(t, "pending_check:tr_approve:1:1", res.Approval.RoundKey)

	av, err := h.eng.AvailableTransitions(bg, AvailableTransitionsRequest{InstanceID: id, Actor: Actor{ID: "usr_c2", Roles: []string{"compliance_lead"}}})
	require.NoError(t, err)
	require.Len(t, av.Items, 1)
	require.Equal(t, "Cleared for Submission", av.Items[0].ToLabel)
	require.Equal(t, []domain.VoteDecision{domain.VoteApprove, domain.VoteReject}, av.Items[0].AllowedDecisions)

	res = h.mustExec(id, "tr_approve", "usr_c2", []string{"compliance_lead"}, domain.VoteApprove, nil)
	require.Equal(t, OutcomeTransitioned, res.Outcome)
	require.Equal(t, "approved", res.Instance.CurrentState)
	require.Equal(t, domain.StatusCompleted, res.Instance.Status)
	require.Equal(t, map[string]any{"has_invoice": true, "has_bol": true, "hs_verified": true}, res.Instance.EntityContext["doc"])

	// exactly one message per lifecycle event (post_action target dedupes).
	types := []string{}
	for _, m := range h.store.messages() {
		types = append(types, m.EventType)
	}
	require.Equal(t, []string{domain.EventInstanceCreated, domain.EventTransitionCompleted, domain.EventVoteRecorded, domain.EventTransitionCompleted}, types)

	trail, err := h.eng.GetAuditTrail(bg, "", id)
	require.NoError(t, err)
	actions := []string{}
	for _, a := range trail {
		actions = append(actions, a.Action)
	}
	require.Equal(t, []string{"CREATED", "TRANSITIONED", "VOTE_RECORDED", "TRANSITIONED"}, actions)

	// customs reject path lands in "rejected".
	inst2, err := h.eng.CreateInstance(bg, CreateInstanceRequest{WorkflowID: def.WorkflowID, CreatedBy: "usr_maker",
		EntityContext: map[string]any{"doc": map[string]any{"has_invoice": true, "has_bol": true}}})
	require.NoError(t, err)
	h.mustExec(inst2.InstanceID, "tr_submit_review", "usr_maker", maker, "", nil)
	res = h.mustExec(inst2.InstanceID, "tr_approve", "usr_c1", []string{"compliance_checker"}, domain.VoteReject, nil)
	require.Equal(t, "rejected", res.Instance.CurrentState)
	require.Equal(t, domain.StatusRejected, res.Instance.Status)
}
