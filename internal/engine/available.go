package engine

import (
	"context"
	"fmt"
	"strings"

	"github.com/faizulg/workflow-engine/internal/domain"
	"github.com/faizulg/workflow-engine/internal/rules"
)

// AvailableTransitions lists the transitions the actor may take now (A12). The request
// entity_context is merged for evaluation only and never persisted.
func (e *Engine) AvailableTransitions(ctx context.Context, req AvailableTransitionsRequest) (AvailableTransitionsResult, error) {
	if strings.TrimSpace(req.Actor.ID) == "" {
		return AvailableTransitionsResult{}, fmt.Errorf("%w: actor.id is required", ErrInvalidRequest)
	}
	reqCtx, err := NormalizeContext(req.EntityContext)
	if err != nil {
		return AvailableTransitionsResult{}, err
	}
	inst, err := e.loadInstance(ctx, req.TenantID, req.InstanceID)
	if err != nil {
		return AvailableTransitionsResult{}, err
	}
	def, err := e.store.GetDefinition(ctx, inst.WorkflowID, inst.WorkflowVersion)
	if err != nil {
		return AvailableTransitionsResult{}, err
	}
	out := AvailableTransitionsResult{
		InstanceID:   inst.InstanceID,
		CurrentState: inst.CurrentState,
		Status:       inst.Status,
		Version:      inst.Version,
		Items:        []AvailableTransition{},
	}
	if inst.Status.IsTerminal() {
		return out, nil
	}
	merged := MergeContext(inst.EntityContext, reqCtx)
	act := rules.Activation{EntityContext: merged, ActorID: req.Actor.ID, ActorRoles: req.Actor.Roles}

	for _, tr := range def.Transitions {
		if tr.From != inst.CurrentState {
			continue
		}
		cfg := tr.ApprovalConfig
		if !hasRole(req.Actor.Roles, tr.AllowedRoles) {
			continue
		}
		if cfg.PreventSelfApproval && req.Actor.ID == inst.CreatedBy {
			continue
		}
		roundKey := currentRoundKey(inst, tr)
		if cfg.Required && hasVoted(inst.Votes, roundKey, req.Actor.ID) {
			continue
		}
		passed, err := e.eval.Evaluate(ctx, rules.ProgramKey{WorkflowID: def.WorkflowID, Version: def.Version, TransitionID: tr.ID},
			tr.GuardExpression, act)
		if err != nil {
			e.log.DebugContext(ctx, "guard evaluation failed in available transitions",
				"instance_id", inst.InstanceID, "transition_id", tr.ID, "error", err)
			passed = false
		}
		item := AvailableTransition{
			ID:               tr.ID,
			Name:             tr.Name,
			From:             tr.From,
			To:               tr.To,
			RequiresApproval: cfg.Required,
			GuardPassed:      passed,
			AllowedDecisions: []domain.VoteDecision{},
		}
		if st, ok := def.FindState(tr.To); ok {
			item.ToLabel = st.Label
		}
		if !cfg.Required {
			if !passed {
				continue
			}
		} else {
			item.Strategy = effectiveStrategy(cfg)
			if passed {
				item.AllowedDecisions = append(item.AllowedDecisions, domain.VoteApprove)
			}
			item.AllowedDecisions = append(item.AllowedDecisions, domain.VoteReject)
			item.Approval = progress(cfg, roundKey, countApprovals(inst.Votes, roundKey))
		}
		out.Items = append(out.Items, item)
	}
	return out, nil
}
