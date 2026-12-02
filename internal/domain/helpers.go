package domain

import "fmt"

func (s InstanceStatus) IsTerminal() bool { return s == StatusCompleted || s == StatusRejected }

// RoundKey format: "<from>:<transition_id>:<workflow_version>:<state_seq>"
func RoundKey(from, transitionID string, workflowVersion int, stateSeq int64) string {
	return fmt.Sprintf("%s:%s:%d:%d", from, transitionID, workflowVersion, stateSeq)
}

// RequiredApprovals: ANY_ONE/"" => 1; QUORUM => max(1, MinApprovals); ALL => EligibleCount (0 => never met).
func RequiredApprovals(c ApprovalConfig) int {
	switch c.Strategy {
	case ApprovalQuorum:
		if c.MinApprovals < 1 {
			return 1
		}
		return c.MinApprovals
	case ApprovalAll:
		return c.EligibleCount
	default:
		return 1
	}
}

func QuorumMet(c ApprovalConfig, approveCount int) bool {
	req := RequiredApprovals(c)
	return req > 0 && approveCount >= req
}

func (d WorkflowDefinition) FindState(id string) (StateSpec, bool) {
	for _, s := range d.States {
		if s.ID == id {
			return s, true
		}
	}
	return StateSpec{}, false
}

func (d WorkflowDefinition) FindTransition(id string) (TransitionSpec, bool) {
	for _, t := range d.Transitions {
		if t.ID == id {
			return t, true
		}
	}
	return TransitionSpec{}, false
}
