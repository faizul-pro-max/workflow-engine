package engine

import "github.com/faizulg/workflow-engine/internal/domain"

// effectiveStrategy defaults an empty strategy to ANY_ONE (A7).
func effectiveStrategy(c domain.ApprovalConfig) domain.ApprovalStrategy {
	if c.Strategy == "" {
		return domain.ApprovalAnyOne
	}
	return c.Strategy
}

// currentRoundKey is the approval round key for tr given the instance's current state_seq (A5).
func currentRoundKey(inst domain.WorkflowInstance, tr domain.TransitionSpec) string {
	return domain.RoundKey(tr.From, tr.ID, inst.WorkflowVersion, inst.StateSeq)
}

// countApprovals counts APPROVE votes in the round.
func countApprovals(votes []domain.ApprovalVote, roundKey string) int {
	n := 0
	for _, v := range votes {
		if v.RoundKey == roundKey && v.Decision == domain.VoteApprove {
			n++
		}
	}
	return n
}

// hasVoted reports whether actorID already cast any vote in the round.
func hasVoted(votes []domain.ApprovalVote, roundKey, actorID string) bool {
	for _, v := range votes {
		if v.RoundKey == roundKey && v.ActorID == actorID {
			return true
		}
	}
	return false
}

// progress builds approval progress for approveCount approvals in roundKey.
func progress(c domain.ApprovalConfig, roundKey string, approveCount int) *ApprovalProgress {
	required := domain.RequiredApprovals(c)
	remaining := required - approveCount
	if remaining < 0 {
		remaining = 0
	}
	return &ApprovalProgress{
		RoundKey:           roundKey,
		Strategy:           effectiveStrategy(c),
		ApproveCount:       approveCount,
		RequiredApprovals:  required,
		RemainingApprovals: remaining,
	}
}

func (p *ApprovalProgress) toEvent() *domain.EventApproval {
	return &domain.EventApproval{
		Strategy:           p.Strategy,
		ApproveCount:       p.ApproveCount,
		RequiredApprovals:  p.RequiredApprovals,
		RemainingApprovals: p.RemainingApprovals,
	}
}

// hasRole reports whether any actor role is in allowed.
func hasRole(actorRoles, allowed []string) bool {
	for _, a := range actorRoles {
		for _, r := range allowed {
			if a == r {
				return true
			}
		}
	}
	return false
}
