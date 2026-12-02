package engine

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"time"

	"github.com/faizulg/workflow-engine/internal/domain"
	"github.com/faizulg/workflow-engine/internal/ids"
	"github.com/faizulg/workflow-engine/internal/ports"
	"github.com/faizulg/workflow-engine/internal/rules"
)

// ExecuteTransition runs the read-evaluate-commit cycle inside a bounded retry loop on
// ports.ErrVersionConflict (spec §7).
func (e *Engine) ExecuteTransition(ctx context.Context, req ExecuteTransitionRequest) (ExecuteTransitionResult, error) {
	if strings.TrimSpace(req.Actor.ID) == "" {
		return ExecuteTransitionResult{}, fmt.Errorf("%w: actor.id is required", ErrInvalidRequest)
	}
	switch req.Decision {
	case "", domain.VoteApprove, domain.VoteReject:
	default:
		return ExecuteTransitionResult{}, fmt.Errorf("%w: decision must be APPROVE or REJECT", ErrInvalidRequest)
	}
	reqCtx, err := NormalizeContext(req.EntityContext)
	if err != nil {
		return ExecuteTransitionResult{}, err
	}

	for attempt := 0; ; attempt++ {
		res, err := e.executeOnce(ctx, req, reqCtx)
		if !errors.Is(err, ports.ErrVersionConflict) {
			return res, err
		}
		if attempt >= e.opts.MaxRetries {
			e.log.WarnContext(ctx, "transition retries exhausted",
				"instance_id", req.InstanceID, "transition_id", req.TransitionID, "attempts", attempt+1)
			return ExecuteTransitionResult{}, err
		}
		if err := e.sleep(ctx, e.backoff(attempt)); err != nil {
			return ExecuteTransitionResult{}, err
		}
	}
}

// backoff = base*2^min(attempt,maxBackoffShift) + rand[0,base).
func (e *Engine) backoff(attempt int) time.Duration {
	shift := min(attempt, maxBackoffShift)
	base := e.opts.RetryBaseDelay
	return base<<shift + time.Duration(rand.Int64N(int64(base)))
}

func (e *Engine) sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// executeOnce performs one read-evaluate-commit attempt.
func (e *Engine) executeOnce(ctx context.Context, req ExecuteTransitionRequest, reqCtx map[string]any) (ExecuteTransitionResult, error) {
	inst, err := e.loadInstance(ctx, req.TenantID, req.InstanceID)
	if err != nil {
		return ExecuteTransitionResult{}, err
	}
	def, err := e.store.GetDefinition(ctx, inst.WorkflowID, inst.WorkflowVersion)
	if err != nil {
		return ExecuteTransitionResult{}, err
	}
	if inst.Status.IsTerminal() {
		return ExecuteTransitionResult{}, fmt.Errorf("%w: instance is %s", ports.ErrInvalidState, inst.Status)
	}
	tr, ok := def.FindTransition(req.TransitionID)
	if !ok || tr.From != inst.CurrentState {
		return ExecuteTransitionResult{}, fmt.Errorf("%w: transition %q is not available from state %q", ports.ErrInvalidState, req.TransitionID, inst.CurrentState)
	}
	if !hasRole(req.Actor.Roles, tr.AllowedRoles) {
		return ExecuteTransitionResult{}, fmt.Errorf("%w: actor has none of the allowed roles", ports.ErrForbidden)
	}
	cfg := tr.ApprovalConfig
	if cfg.PreventSelfApproval && req.Actor.ID == inst.CreatedBy {
		return ExecuteTransitionResult{}, fmt.Errorf("%w: self-approval is not allowed", ports.ErrForbidden)
	}
	decision := req.Decision
	if !cfg.Required && decision == domain.VoteReject {
		return ExecuteTransitionResult{}, fmt.Errorf("%w: REJECT is only valid on approval transitions", ErrInvalidRequest)
	}
	if cfg.Required && decision == "" {
		decision = domain.VoteApprove
	}

	merged := MergeContext(inst.EntityContext, reqCtx)

	if !(cfg.Required && decision == domain.VoteReject) {
		ok, err := e.eval.Evaluate(ctx, rules.ProgramKey{WorkflowID: def.WorkflowID, Version: def.Version, TransitionID: tr.ID},
			tr.GuardExpression, rules.Activation{EntityContext: merged, ActorID: req.Actor.ID, ActorRoles: req.Actor.Roles})
		if err != nil {
			return ExecuteTransitionResult{}, err
		}
		if !ok {
			return ExecuteTransitionResult{}, ports.ErrGuardFailed
		}
	}

	cmd, res, err := e.buildCommit(def, inst, tr, req, decision, merged)
	if err != nil {
		return ExecuteTransitionResult{}, err
	}
	stored, err := e.store.CommitTransition(ctx, cmd)
	if err != nil {
		return ExecuteTransitionResult{}, err
	}
	res.Instance = stored
	return res, nil
}

// buildCommit computes the next instance state, vote, audit entry and outbox messages.
func (e *Engine) buildCommit(def domain.WorkflowDefinition, inst domain.WorkflowInstance, tr domain.TransitionSpec,
	req ExecuteTransitionRequest, decision domain.VoteDecision, merged map[string]any,
) (ports.TransitionCommit, ExecuteTransitionResult, error) {
	now := e.now()
	cfg := tr.ApprovalConfig
	next := inst
	next.EntityContext = merged
	next.UpdatedAt = now

	var (
		res       ExecuteTransitionResult
		vote      *domain.ApprovalVote
		action    string
		lifecycle string
		completed bool
		eventTo   = tr.To
		details   = map[string]any{}
	)
	if req.Comment != "" {
		details["comment"] = req.Comment
	}

	advance := func() {
		next.CurrentState = tr.To
		next.StateSeq++
		next.Status = domain.StatusActive
		if st, ok := def.FindState(tr.To); ok && st.Type == domain.StateFinal {
			next.Status = domain.StatusCompleted
		}
		res.Outcome = OutcomeTransitioned
		action = domain.AuditActionTransitioned
		lifecycle = domain.EventTransitionCompleted
		completed = true
	}

	if !cfg.Required {
		advance()
	} else {
		roundKey := currentRoundKey(inst, tr)
		if hasVoted(inst.Votes, roundKey, req.Actor.ID) {
			return ports.TransitionCommit{}, ExecuteTransitionResult{}, ports.ErrDuplicateVote
		}
		roles := append([]string{}, req.Actor.Roles...)
		vote = &domain.ApprovalVote{
			VoteID:       e.opts.NewID(ids.PrefixVote),
			InstanceID:   inst.InstanceID,
			TransitionID: tr.ID,
			FromState:    tr.From,
			RoundKey:     roundKey,
			ActorID:      req.Actor.ID,
			Roles:        roles,
			Decision:     decision,
			Comment:      req.Comment,
			VotedAt:      now,
		}
		approveCount := countApprovals(inst.Votes, roundKey)
		if decision == domain.VoteReject {
			if cfg.RejectState != "" {
				eventTo = cfg.RejectState
				if cfg.RejectState != inst.CurrentState {
					next.CurrentState = cfg.RejectState
					next.StateSeq++
				}
			} else {
				eventTo = tr.From
			}
			next.Status = domain.StatusRejected
			res.Outcome = OutcomeRejected
			action = domain.AuditActionRejected
			lifecycle = domain.EventTransitionRejected
		} else {
			approveCount++
			if domain.QuorumMet(cfg, approveCount) {
				advance()
			} else {
				next.Status = domain.StatusPendingApproval
				res.Outcome = OutcomeVoteRecorded
				action = domain.AuditActionVoteRecorded
				lifecycle = domain.EventVoteRecorded
			}
		}
		res.Vote = vote
		res.Approval = progress(cfg, roundKey, approveCount)
		details["decision"] = string(decision)
		details["vote_id"] = vote.VoteID
		details["round_key"] = roundKey
		details["approve_count"] = res.Approval.ApproveCount
		details["required_approvals"] = res.Approval.RequiredApprovals
	}
	if len(details) == 0 {
		details = nil
	}

	audit := domain.AuditEntry{
		EventID:      e.opts.NewID(ids.PrefixEvent),
		InstanceID:   inst.InstanceID,
		WorkflowID:   inst.WorkflowID,
		Version:      inst.WorkflowVersion,
		TransitionID: tr.ID,
		FromState:    inst.CurrentState,
		ToState:      next.CurrentState,
		ActorID:      req.Actor.ID,
		Action:       action,
		Outcome:      string(next.Status),
		Details:      details,
		OccurredAt:   now,
	}

	evInst := eventInstance(next)
	evInst.Version = inst.Version + 1
	payload := domain.EventPayload{
		OccurredAt: now,
		TenantID:   inst.TenantID,
		Instance:   evInst,
		Transition: &domain.EventTransition{ID: tr.ID, Name: tr.Name, From: tr.From, To: eventTo},
		Actor:      domain.EventActor{ID: req.Actor.ID, Roles: append([]string{}, req.Actor.Roles...)},
	}
	if vote != nil {
		payload.Vote = &domain.EventVote{VoteID: vote.VoteID, Decision: vote.Decision, Comment: vote.Comment, RoundKey: vote.RoundKey}
		payload.Approval = res.Approval.toEvent()
	}
	msgs, err := e.buildMessages(lifecycle, completed, tr, now, payload)
	if err != nil {
		return ports.TransitionCommit{}, ExecuteTransitionResult{}, err
	}

	return ports.TransitionCommit{
		ExpectedVersion: inst.Version,
		Instance:        next,
		AppendedVote:    vote,
		Audit:           audit,
		Outbox:          msgs,
	}, res, nil
}
