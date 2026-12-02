package definition

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/faizulg/workflow-engine/internal/domain"
	"github.com/faizulg/workflow-engine/internal/rules"
)

var idPattern = regexp.MustCompile(`^[A-Za-z0-9_.\-]{1,128}$`)

// validator accumulates issues for a single Validate call.
type validator struct {
	def    domain.WorkflowDefinition
	issues []Issue
	// states maps a state id to the index of its first occurrence.
	states map[string]int
}

// Validate checks graph invariants and CEL guards and returns every issue
// found (errors and warnings). A nil compiler skips guard checks.
func Validate(def domain.WorkflowDefinition, c rules.Compiler) Result {
	v := &validator{def: def, issues: []Issue{}, states: map[string]int{}}
	v.validateWorkflow()
	v.validateStates()
	v.validateTransitions()
	v.validateGuards(c)
	v.validateReachability()
	return Result{Issues: v.issues}
}

func (v *validator) errorf(path, code, format string, args ...any) {
	v.issues = append(v.issues, Issue{Path: path, Code: code, Message: fmt.Sprintf(format, args...), Severity: SeverityError})
}

func (v *validator) warnf(path, code, format string, args ...any) {
	v.issues = append(v.issues, Issue{Path: path, Code: code, Message: fmt.Sprintf(format, args...), Severity: SeverityWarning})
}

func (v *validator) checkID(path, kind, id string) {
	if !idPattern.MatchString(id) {
		v.errorf(path, CodeInvalidID, "%s id %q must match %s", kind, id, idPattern.String())
	}
}

func (v *validator) validateWorkflow() {
	if strings.TrimSpace(v.def.WorkflowID) == "" {
		v.errorf("workflow_id", CodeEmptyWorkflowID, "workflow_id must not be empty")
		return
	}
	v.checkID("workflow_id", "workflow", v.def.WorkflowID)
}

func validStateType(t domain.StateType) bool {
	switch t {
	case domain.StateInitial, domain.StateIntermediate, domain.StateFinal:
		return true
	}
	return false
}

func (v *validator) validateStates() {
	def := v.def
	if len(def.States) == 0 {
		v.errorf("states", CodeEmptyStates, "a workflow must define at least one state")
	}
	var initials []int
	finals := 0
	for i, s := range def.States {
		path := fmt.Sprintf("states[%d]", i)
		v.checkID(path+".id", "state", s.ID)
		if first, dup := v.states[s.ID]; dup {
			v.errorf(path+".id", CodeDuplicateStateID, "state id %q is already used by states[%d]", s.ID, first)
		} else {
			v.states[s.ID] = i
		}
		if !validStateType(s.Type) {
			v.errorf(path+".type", CodeInvalidStateType, "state type %q must be one of INITIAL, INTERMEDIATE, FINAL", s.Type)
		}
		switch s.Type {
		case domain.StateInitial:
			initials = append(initials, i)
		case domain.StateFinal:
			finals++
		}
	}

	if len(initials) > 1 {
		ids := make([]string, len(initials))
		for k, i := range initials {
			ids[k] = def.States[i].ID
		}
		v.errorf("states", CodeMultipleInitialStates, "exactly one INITIAL state is allowed, found %d (%s)", len(initials), strings.Join(ids, ", "))
	}

	if idx, ok := v.states[def.InitialState]; !ok || def.InitialState == "" {
		v.errorf("initial_state", CodeInitialStateMissing, "initial_state %q does not reference a defined state", def.InitialState)
	} else if t := def.States[idx].Type; t != domain.StateInitial {
		v.errorf("initial_state", CodeInitialStateWrongType, "initial_state %q has type %q, want INITIAL", def.InitialState, t)
	}

	if len(def.States) > 0 && finals == 0 {
		v.errorf("states", CodeNoFinalState, "a workflow must define at least one FINAL state")
	}
}

func validStrategy(s domain.ApprovalStrategy) bool {
	switch s {
	case "", domain.ApprovalAnyOne, domain.ApprovalAll, domain.ApprovalQuorum:
		return true
	}
	return false
}

func (v *validator) stateType(id string) (domain.StateType, bool) {
	idx, ok := v.states[id]
	if !ok {
		return "", false
	}
	return v.def.States[idx].Type, true
}

func (v *validator) validateTransitions() {
	seen := map[string]int{}
	for i, t := range v.def.Transitions {
		path := fmt.Sprintf("transitions[%d]", i)
		v.checkID(path+".id", "transition", t.ID)
		if first, dup := seen[t.ID]; dup {
			v.errorf(path+".id", CodeDuplicateTransitionID, "transition id %q is already used by transitions[%d]", t.ID, first)
		} else {
			seen[t.ID] = i
		}
		if strings.TrimSpace(t.Name) == "" {
			v.warnf(path+".name", CodeEmptyTransitionName, "transition %q has no name", t.ID)
		}

		if ft, ok := v.stateType(t.From); !ok {
			v.errorf(path+".from", CodeUnknownFromState, "from state %q is not defined", t.From)
		} else if ft == domain.StateFinal {
			v.errorf(path+".from", CodeTransitionFromFinal, "transition leaves FINAL state %q", t.From)
		}
		if _, ok := v.stateType(t.To); !ok {
			v.errorf(path+".to", CodeUnknownToState, "to state %q is not defined", t.To)
		}

		if len(t.AllowedRoles) == 0 {
			v.errorf(path+".allowed_roles", CodeEmptyAllowedRoles, "allowed_roles must contain at least one role")
		}

		v.validateApproval(path+".approval_config", t.ApprovalConfig)

		for j, pa := range t.PostActions {
			if pa.Type != domain.PostActionWebhook && pa.Type != domain.PostActionEvent {
				v.errorf(fmt.Sprintf("%s.post_actions[%d].type", path, j), CodeInvalidPostAction,
					"post action type %q must be one of %s, %s", pa.Type, domain.PostActionWebhook, domain.PostActionEvent)
			}
		}
	}
}

func (v *validator) validateApproval(path string, ac domain.ApprovalConfig) {
	if !ac.Required {
		var set []string
		if ac.Strategy != "" {
			set = append(set, "strategy")
		}
		if ac.MinApprovals != 0 {
			set = append(set, "min_approvals")
		}
		if ac.EligibleCount != 0 {
			set = append(set, "eligible_count")
		}
		if ac.RejectState != "" {
			set = append(set, "reject_state")
		}
		if len(set) > 0 {
			v.warnf(path, CodeApprovalFieldsIgnored, "%s ignored because required is false", strings.Join(set, ", "))
		}
		return
	}

	if !validStrategy(ac.Strategy) {
		v.errorf(path+".strategy", CodeInvalidStrategy, "strategy %q must be one of ANY_ONE, ALL, QUORUM", ac.Strategy)
	}
	switch ac.Strategy {
	case domain.ApprovalQuorum:
		if ac.MinApprovals < 1 {
			v.errorf(path+".min_approvals", CodeQuorumMinApprovals, "QUORUM requires min_approvals >= 1, got %d", ac.MinApprovals)
		}
	case domain.ApprovalAll:
		if ac.EligibleCount < 1 {
			v.errorf(path+".eligible_count", CodeAllEligibleCount, "ALL requires eligible_count >= 1, got %d", ac.EligibleCount)
		}
	}
	if ac.RejectState != "" {
		if _, ok := v.stateType(ac.RejectState); !ok {
			v.errorf(path+".reject_state", CodeUnknownRejectState, "reject_state %q is not defined", ac.RejectState)
		}
	}
}

func (v *validator) validateGuards(c rules.Compiler) {
	if c == nil {
		return
	}
	for i, t := range v.def.Transitions {
		if strings.TrimSpace(t.GuardExpression) == "" {
			continue
		}
		err := c.Check(t.GuardExpression)
		if err == nil {
			continue
		}
		path := fmt.Sprintf("transitions[%d].guard_expression", i)
		var ce *rules.CompileError
		if errors.As(err, &ce) && len(ce.Issues) > 0 {
			msgs := make([]string, 0, len(ce.Issues))
			for _, is := range ce.Issues {
				if is.Line > 0 {
					msgs = append(msgs, fmt.Sprintf("%d:%d: %s", is.Line, is.Column, is.Message))
				} else {
					msgs = append(msgs, is.Message)
				}
			}
			v.errorf(path, CodeCELCompileError, "%s", strings.Join(msgs, "; "))
			continue
		}
		v.errorf(path, CodeCELCompileError, "%s", err.Error())
	}
}

// validateReachability warns about states not reachable from initial_state
// via transition targets and (for approval transitions) reject_state edges.
func (v *validator) validateReachability() {
	if _, ok := v.states[v.def.InitialState]; !ok {
		return
	}
	adj := map[string][]string{}
	for _, t := range v.def.Transitions {
		adj[t.From] = append(adj[t.From], t.To)
		if t.ApprovalConfig.Required && t.ApprovalConfig.RejectState != "" {
			adj[t.From] = append(adj[t.From], t.ApprovalConfig.RejectState)
		}
	}
	reached := map[string]bool{v.def.InitialState: true}
	queue := []string{v.def.InitialState}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, next := range adj[cur] {
			if !reached[next] {
				reached[next] = true
				queue = append(queue, next)
			}
		}
	}
	for i, s := range v.def.States {
		if v.states[s.ID] != i { // duplicates are reported elsewhere
			continue
		}
		if !reached[s.ID] {
			v.warnf(fmt.Sprintf("states[%d].id", i), CodeUnreachableState, "state %q is not reachable from initial state %q", s.ID, v.def.InitialState)
		}
	}
}
