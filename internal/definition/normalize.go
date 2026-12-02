package definition

import (
	"strings"

	"github.com/faizulg/workflow-engine/internal/domain"
)

// Normalize returns a copy of def with defaults applied; def is not modified:
//   - nil States/Transitions/AllowedRoles become empty slices;
//   - guard expressions are trimmed;
//   - a required approval with an empty strategy gets ANY_ONE.
func Normalize(def domain.WorkflowDefinition) domain.WorkflowDefinition {
	out := def

	out.States = make([]domain.StateSpec, len(def.States))
	copy(out.States, def.States)

	out.Transitions = make([]domain.TransitionSpec, len(def.Transitions))
	for i, t := range def.Transitions {
		nt := t
		nt.AllowedRoles = make([]string, len(t.AllowedRoles))
		copy(nt.AllowedRoles, t.AllowedRoles)
		if t.PostActions != nil {
			nt.PostActions = make([]domain.PostActionSpec, len(t.PostActions))
			copy(nt.PostActions, t.PostActions)
		}
		nt.GuardExpression = strings.TrimSpace(t.GuardExpression)
		if nt.ApprovalConfig.Required && nt.ApprovalConfig.Strategy == "" {
			nt.ApprovalConfig.Strategy = domain.ApprovalAnyOne
		}
		out.Transitions[i] = nt
	}
	return out
}
