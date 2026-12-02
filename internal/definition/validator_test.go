package definition

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/faizulg/workflow-engine/internal/domain"
	"github.com/faizulg/workflow-engine/internal/rules"
)

func compiler(t *testing.T) rules.Compiler {
	t.Helper()
	e, err := rules.NewCELEvaluator()
	require.NoError(t, err)
	return e
}

func loadCustoms(t *testing.T) domain.WorkflowDefinition {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "examples", "customs_clearance.json"))
	require.NoError(t, err)
	var def domain.WorkflowDefinition
	require.NoError(t, json.Unmarshal(b, &def))
	return def
}

// base returns a minimal valid definition: start -> end.
func base() domain.WorkflowDefinition {
	return domain.WorkflowDefinition{
		WorkflowID:   "wf_test",
		InitialState: "start",
		States: []domain.StateSpec{
			{ID: "start", Label: "Start", Type: domain.StateInitial},
			{ID: "mid", Label: "Mid", Type: domain.StateIntermediate},
			{ID: "end", Label: "End", Type: domain.StateFinal},
		},
		Transitions: []domain.TransitionSpec{
			{ID: "t1", Name: "Go", From: "start", To: "mid", AllowedRoles: []string{"r"}},
			{ID: "t2", Name: "Finish", From: "mid", To: "end", AllowedRoles: []string{"r"}},
		},
	}
}

func codes(r Result, sev Severity) []string {
	var out []string
	for _, i := range r.Issues {
		if i.Severity == sev {
			out = append(out, i.Code)
		}
	}
	return out
}

func findIssue(r Result, code string) (Issue, bool) {
	for _, i := range r.Issues {
		if i.Code == code {
			return i, true
		}
	}
	return Issue{}, false
}

func TestCustomsExampleValid(t *testing.T) {
	def := loadCustoms(t)
	res := Validate(Normalize(def), compiler(t))
	require.NotNil(t, res.Issues)
	require.Empty(t, res.Issues, "%+v", res.Issues)
	require.True(t, res.Valid())
	require.NoError(t, res.Err())

	// Also valid without normalization.
	require.Empty(t, codes(Validate(def, compiler(t)), SeverityError))
}

func TestBaseValid(t *testing.T) {
	res := Validate(base(), compiler(t))
	require.NotNil(t, res.Issues)
	require.Empty(t, res.Issues, "%+v", res.Issues)
}

func TestErrorCodes(t *testing.T) {
	tests := []struct {
		code   string
		path   string
		mutate func(d *domain.WorkflowDefinition)
	}{
		{CodeEmptyWorkflowID, "workflow_id", func(d *domain.WorkflowDefinition) { d.WorkflowID = "  " }},
		{CodeInvalidID, "workflow_id", func(d *domain.WorkflowDefinition) { d.WorkflowID = "bad id!" }},
		{CodeInvalidID, "states[1].id", func(d *domain.WorkflowDefinition) {
			d.States[1].ID = "m/id"
			d.Transitions[0].To = "m/id"
			d.Transitions[1].From = "m/id"
		}},
		{CodeInvalidID, "transitions[0].id", func(d *domain.WorkflowDefinition) { d.Transitions[0].ID = strings.Repeat("a", 129) }},
		{CodeInvalidID, "transitions[1].id", func(d *domain.WorkflowDefinition) { d.Transitions[1].ID = "" }},
		{CodeEmptyStates, "states", func(d *domain.WorkflowDefinition) { d.States = nil; d.Transitions = nil }},
		{CodeDuplicateStateID, "states[2].id", func(d *domain.WorkflowDefinition) { d.States[2].ID = "mid" }},
		{CodeInvalidStateType, "states[1].type", func(d *domain.WorkflowDefinition) { d.States[1].Type = "MIDDLE" }},
		{CodeInitialStateMissing, "initial_state", func(d *domain.WorkflowDefinition) { d.InitialState = "nope" }},
		{CodeInitialStateMissing, "initial_state", func(d *domain.WorkflowDefinition) { d.InitialState = "" }},
		{CodeInitialStateWrongType, "initial_state", func(d *domain.WorkflowDefinition) { d.InitialState = "mid" }},
		{CodeMultipleInitialStates, "states", func(d *domain.WorkflowDefinition) { d.States[1].Type = domain.StateInitial }},
		{CodeNoFinalState, "states", func(d *domain.WorkflowDefinition) { d.States[2].Type = domain.StateIntermediate }},
		{CodeDuplicateTransitionID, "transitions[1].id", func(d *domain.WorkflowDefinition) { d.Transitions[1].ID = "t1" }},
		{CodeUnknownFromState, "transitions[0].from", func(d *domain.WorkflowDefinition) { d.Transitions[0].From = "ghost" }},
		{CodeUnknownToState, "transitions[0].to", func(d *domain.WorkflowDefinition) { d.Transitions[0].To = "ghost" }},
		{CodeTransitionFromFinal, "transitions[2].from", func(d *domain.WorkflowDefinition) {
			d.Transitions = append(d.Transitions, domain.TransitionSpec{ID: "t3", Name: "Back", From: "end", To: "start", AllowedRoles: []string{"r"}})
		}},
		{CodeEmptyAllowedRoles, "transitions[0].allowed_roles", func(d *domain.WorkflowDefinition) { d.Transitions[0].AllowedRoles = nil }},
		{CodeInvalidStrategy, "transitions[0].approval_config.strategy", func(d *domain.WorkflowDefinition) {
			d.Transitions[0].ApprovalConfig = domain.ApprovalConfig{Required: true, Strategy: "MAJORITY"}
		}},
		{CodeQuorumMinApprovals, "transitions[0].approval_config.min_approvals", func(d *domain.WorkflowDefinition) {
			d.Transitions[0].ApprovalConfig = domain.ApprovalConfig{Required: true, Strategy: domain.ApprovalQuorum}
		}},
		{CodeAllEligibleCount, "transitions[0].approval_config.eligible_count", func(d *domain.WorkflowDefinition) {
			d.Transitions[0].ApprovalConfig = domain.ApprovalConfig{Required: true, Strategy: domain.ApprovalAll}
		}},
		{CodeUnknownRejectState, "transitions[0].approval_config.reject_state", func(d *domain.WorkflowDefinition) {
			d.Transitions[0].ApprovalConfig = domain.ApprovalConfig{Required: true, RejectState: "ghost"}
		}},
		{CodeCELCompileError, "transitions[0].guard_expression", func(d *domain.WorkflowDefinition) { d.Transitions[0].GuardExpression = "1 + 2" }},
		{CodeCELCompileError, "transitions[1].guard_expression", func(d *domain.WorkflowDefinition) { d.Transitions[1].GuardExpression = "undefined_var == 1" }},
		{CodeInvalidPostAction, "transitions[0].post_actions[1].type", func(d *domain.WorkflowDefinition) {
			d.Transitions[0].PostActions = []domain.PostActionSpec{{Type: domain.PostActionEvent}, {Type: "EMAIL"}}
		}},
	}
	for _, tc := range tests {
		t.Run(tc.code+"/"+tc.path, func(t *testing.T) {
			def := base()
			tc.mutate(&def)
			res := Validate(def, compiler(t))
			require.False(t, res.Valid())
			found := false
			for _, is := range res.Issues {
				if is.Code == tc.code && is.Path == tc.path {
					found = true
					require.Equal(t, SeverityError, is.Severity)
					require.NotEmpty(t, is.Message)
				}
			}
			require.True(t, found, "want %s at %s, got %+v", tc.code, tc.path, res.Issues)

			err := res.Err()
			require.ErrorIs(t, err, ErrInvalidDefinition)
			var ve *ValidationError
			require.True(t, errors.As(err, &ve))
			require.Equal(t, res.Issues, ve.Issues)
		})
	}
}

func TestWarnings(t *testing.T) {
	tests := []struct {
		code   string
		path   string
		mutate func(d *domain.WorkflowDefinition)
	}{
		{CodeUnreachableState, "states[1].id", func(d *domain.WorkflowDefinition) {
			d.Transitions = []domain.TransitionSpec{{ID: "t1", Name: "Go", From: "start", To: "end", AllowedRoles: []string{"r"}}}
		}},
		{CodeEmptyTransitionName, "transitions[0].name", func(d *domain.WorkflowDefinition) { d.Transitions[0].Name = " " }},
		{CodeApprovalFieldsIgnored, "transitions[0].approval_config", func(d *domain.WorkflowDefinition) {
			d.Transitions[0].ApprovalConfig = domain.ApprovalConfig{Strategy: domain.ApprovalQuorum, MinApprovals: 2}
		}},
	}
	for _, tc := range tests {
		t.Run(tc.code, func(t *testing.T) {
			def := base()
			tc.mutate(&def)
			res := Validate(def, compiler(t))
			require.True(t, res.Valid(), "%+v", res.Issues)
			require.NoError(t, res.Err())
			is, ok := findIssue(res, tc.code)
			require.True(t, ok, "%+v", res.Issues)
			require.Equal(t, SeverityWarning, is.Severity)
			require.Equal(t, tc.path, is.Path)
		})
	}
}

func TestRejectStateMakesStateReachable(t *testing.T) {
	def := loadCustoms(t)
	def.Transitions[1].ApprovalConfig.RejectState = ""
	res := Validate(def, compiler(t))
	is, ok := findIssue(res, CodeUnreachableState)
	require.True(t, ok)
	require.Equal(t, "states[3].id", is.Path)
	require.Contains(t, is.Message, "rejected")
}

func TestReportsAllIssues(t *testing.T) {
	def := base()
	def.WorkflowID = ""
	def.Transitions[0].AllowedRoles = nil
	def.Transitions[0].GuardExpression = "nope"
	def.Transitions[1].To = "ghost"
	res := Validate(def, compiler(t))
	got := codes(res, SeverityError)
	require.ElementsMatch(t, []string{CodeEmptyWorkflowID, CodeEmptyAllowedRoles, CodeCELCompileError, CodeUnknownToState}, got)
}

func TestCELIssueOnePerTransition(t *testing.T) {
	def := base()
	def.Transitions[0].GuardExpression = "a == 1 && b == 2"
	res := Validate(def, compiler(t))
	var n int
	for _, is := range res.Issues {
		if is.Code == CodeCELCompileError {
			n++
			require.Contains(t, is.Message, "a")
			require.Contains(t, is.Message, "; ")
			require.Contains(t, is.Message, "1:")
		}
	}
	require.Equal(t, 1, n)
}

type errCompiler struct{}

func (errCompiler) Check(string) error { return errors.New("boom") }

func TestGuardsWithOtherCompilers(t *testing.T) {
	def := base()
	def.Transitions[0].GuardExpression = "doc.a == 1"
	res := Validate(def, errCompiler{})
	is, ok := findIssue(res, CodeCELCompileError)
	require.True(t, ok)
	require.Equal(t, "boom", is.Message)

	// nil compiler skips guard checks.
	require.Empty(t, Validate(def, nil).Issues)
}

func TestRequiredApprovalValidStrategies(t *testing.T) {
	for _, ac := range []domain.ApprovalConfig{
		{Required: true},
		{Required: true, Strategy: domain.ApprovalAnyOne},
		{Required: true, Strategy: domain.ApprovalQuorum, MinApprovals: 1},
		{Required: true, Strategy: domain.ApprovalAll, EligibleCount: 3},
		{Required: true, PreventSelfApproval: true, RejectState: "end"},
		{PreventSelfApproval: true}, // applies to non-approval transitions too: no warning
	} {
		def := base()
		def.Transitions[0].ApprovalConfig = ac
		res := Validate(def, compiler(t))
		require.Empty(t, res.Issues, "%+v -> %+v", ac, res.Issues)
	}
}

func TestNormalize(t *testing.T) {
	def := base()
	def.Transitions[0].GuardExpression = "  doc.a == 1 \n"
	def.Transitions[0].ApprovalConfig = domain.ApprovalConfig{Required: true}
	def.Transitions[1].AllowedRoles = nil
	def.Transitions[1].ApprovalConfig = domain.ApprovalConfig{Required: false}
	def.Transitions[1].PostActions = []domain.PostActionSpec{{Type: domain.PostActionWebhook}}
	orig := base()
	orig.Transitions[0].GuardExpression = def.Transitions[0].GuardExpression
	orig.Transitions[0].ApprovalConfig = def.Transitions[0].ApprovalConfig
	orig.Transitions[1].AllowedRoles = nil
	orig.Transitions[1].PostActions = []domain.PostActionSpec{{Type: domain.PostActionWebhook}}

	n := Normalize(def)
	require.Equal(t, "doc.a == 1", n.Transitions[0].GuardExpression)
	require.Equal(t, domain.ApprovalAnyOne, n.Transitions[0].ApprovalConfig.Strategy)
	require.Equal(t, domain.ApprovalStrategy(""), n.Transitions[1].ApprovalConfig.Strategy)
	require.NotNil(t, n.Transitions[1].AllowedRoles)
	require.Empty(t, n.Transitions[1].AllowedRoles)

	// Input is not mutated, including through shared slices.
	n.States[0].Label = "changed"
	n.Transitions[0].AllowedRoles[0] = "changed"
	n.Transitions[1].PostActions[0].Target = "changed"
	require.True(t, reflect.DeepEqual(orig, def), "input mutated")

	empty := Normalize(domain.WorkflowDefinition{})
	require.NotNil(t, empty.States)
	require.NotNil(t, empty.Transitions)
	require.Empty(t, empty.States)
	require.Empty(t, empty.Transitions)

	// JSON round-trip shows [] rather than null.
	b, err := json.Marshal(empty)
	require.NoError(t, err)
	require.Contains(t, string(b), `"states":[]`)
	require.Contains(t, string(b), `"transitions":[]`)
}

func TestNormalizeIdempotent(t *testing.T) {
	def := loadCustoms(t)
	once := Normalize(def)
	require.Equal(t, once, Normalize(once))
}
