package rules

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

var (
	ErrCompile    = errors.New("guard expression compile error")
	ErrEvaluation = errors.New("guard expression evaluation error") // runtime error or non-bool result
)

// Variables declared in the CEL environment.
//
//	doc, invoice, actor : dyn
//	ctx                 : map(string, dyn)  -- the full merged entity_context
var DeclaredVariables = []string{"doc", "invoice", "actor", "ctx"}

type Issue struct {
	Message string `json:"message"`
	Line    int    `json:"line,omitempty"`
	Column  int    `json:"column,omitempty"`
}

type CompileError struct {
	Expression string
	Issues     []Issue
}

func (e *CompileError) Error() string {
	msgs := make([]string, 0, len(e.Issues))
	for _, i := range e.Issues {
		msgs = append(msgs, i.Message)
	}
	return fmt.Sprintf("%s: %s", ErrCompile.Error(), strings.Join(msgs, "; "))
}
func (e *CompileError) Unwrap() error { return ErrCompile }

type ProgramKey struct {
	WorkflowID   string
	Version      int
	TransitionID string
}

func (k ProgramKey) String() string {
	return fmt.Sprintf("%s:v%d:%s", k.WorkflowID, k.Version, k.TransitionID)
}

type Activation struct {
	EntityContext map[string]any // merged entity_context
	ActorID       string
	ActorRoles    []string
}

type Compiler interface {
	// Check parses and type-checks expr. nil, or *CompileError. Empty/whitespace => nil.
	Check(expr string) error
}

type Evaluator interface {
	Compiler
	// Evaluate: empty expr => (true, nil). Compiles and caches per (key, expr).
	// Returns (bool, nil) on success; *CompileError; or an error wrapping ErrEvaluation.
	Evaluate(ctx context.Context, key ProgramKey, expr string, act Activation) (bool, error)
}
