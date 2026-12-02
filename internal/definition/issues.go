package definition

import (
	"errors"
	"fmt"
)

var ErrInvalidDefinition = errors.New("invalid workflow definition")

type Severity string

const (
	SeverityError   Severity = "error"
	SeverityWarning Severity = "warning"
)

// Issue codes
const (
	CodeEmptyWorkflowID       = "EMPTY_WORKFLOW_ID"
	CodeInvalidID             = "INVALID_ID" // ids must match ^[A-Za-z0-9_.\-]{1,128}$
	CodeEmptyStates           = "EMPTY_STATES"
	CodeDuplicateStateID      = "DUPLICATE_STATE_ID"
	CodeInvalidStateType      = "INVALID_STATE_TYPE"
	CodeInitialStateMissing   = "INITIAL_STATE_MISSING"
	CodeInitialStateWrongType = "INITIAL_STATE_WRONG_TYPE"
	CodeMultipleInitialStates = "MULTIPLE_INITIAL_STATES"
	CodeNoFinalState          = "NO_FINAL_STATE"
	CodeDuplicateTransitionID = "DUPLICATE_TRANSITION_ID"
	CodeUnknownFromState      = "UNKNOWN_FROM_STATE"
	CodeUnknownToState        = "UNKNOWN_TO_STATE"
	CodeTransitionFromFinal   = "TRANSITION_FROM_FINAL"
	CodeEmptyAllowedRoles     = "EMPTY_ALLOWED_ROLES"
	CodeInvalidStrategy       = "INVALID_STRATEGY"
	CodeQuorumMinApprovals    = "QUORUM_MIN_APPROVALS"
	CodeAllEligibleCount      = "ALL_ELIGIBLE_COUNT"
	CodeUnknownRejectState    = "UNKNOWN_REJECT_STATE"
	CodeCELCompileError       = "CEL_COMPILE_ERROR"
	CodeInvalidPostAction     = "INVALID_POST_ACTION"
	CodeUnreachableState      = "UNREACHABLE_STATE"       // warning
	CodeEmptyTransitionName   = "EMPTY_TRANSITION_NAME"   // warning
	CodeApprovalFieldsIgnored = "APPROVAL_FIELDS_IGNORED" // warning: strategy etc. set while required=false
)

type Issue struct {
	Path     string   `json:"path"` // e.g. "transitions[1].guard_expression", "states[0].id", "initial_state"
	Code     string   `json:"code"`
	Message  string   `json:"message"`
	Severity Severity `json:"severity"`
}

type Result struct {
	Issues []Issue `json:"issues"` // never nil
}

func (r Result) Valid() bool {
	for _, i := range r.Issues {
		if i.Severity == SeverityError {
			return false
		}
	}
	return true
}

func (r Result) Err() error {
	if r.Valid() {
		return nil
	}
	return &ValidationError{Issues: r.Issues}
}

type ValidationError struct{ Issues []Issue }

func (e *ValidationError) Error() string {
	return fmt.Sprintf("%s: %d issue(s)", ErrInvalidDefinition.Error(), len(e.Issues))
}
func (e *ValidationError) Unwrap() error { return ErrInvalidDefinition }
