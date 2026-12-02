package rules

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/ext"
)

const (
	// programCostLimit bounds the runtime cost of a single guard evaluation.
	programCostLimit = 100_000
	// interruptCheckFrequency is the number of comprehension iterations between
	// checks for context cancellation.
	interruptCheckFrequency = 100
)

// cacheKey identifies a compiled program: the definition/transition it belongs
// to plus the exact expression text, so an edited expression never reuses a
// stale program.
type cacheKey struct {
	program string
	expr    string
}

// CELEvaluator implements Evaluator using cel-go. It is safe for concurrent use.
type CELEvaluator struct {
	env *cel.Env

	mu       sync.RWMutex
	programs map[cacheKey]cel.Program

	// compiles counts programs built and cached (observability and tests).
	compiles atomic.Int64
}

var _ Evaluator = (*CELEvaluator)(nil)

// NewCELEvaluator builds the shared CEL environment.
func NewCELEvaluator() (*CELEvaluator, error) {
	env, err := cel.NewEnv(
		cel.Variable("doc", cel.DynType),
		cel.Variable("invoice", cel.DynType),
		cel.Variable("actor", cel.DynType),
		cel.Variable("ctx", cel.MapType(cel.StringType, cel.DynType)),
		// JSON numbers arrive as float64; this allows `invoice.amount <= 100000`.
		cel.CrossTypeNumericComparisons(true),
		ext.Strings(),
	)
	if err != nil {
		return nil, fmt.Errorf("rules: build CEL environment: %w", err)
	}
	return &CELEvaluator{env: env, programs: make(map[cacheKey]cel.Program)}, nil
}

// Check parses and type-checks expr. Empty/whitespace => nil; otherwise nil or *CompileError.
func (e *CELEvaluator) Check(expr string) error {
	expr = strings.TrimSpace(expr)
	if expr == "" {
		return nil
	}
	if _, err := e.compile(expr); err != nil {
		return err
	}
	return nil
}

// compile parses and type-checks a non-empty, trimmed expression.
func (e *CELEvaluator) compile(expr string) (*cel.Ast, error) {
	ast, iss := e.env.Compile(expr)
	if iss != nil && iss.Err() != nil {
		errs := iss.Errors()
		ce := &CompileError{Expression: expr, Issues: make([]Issue, 0, len(errs))}
		for _, ie := range errs {
			is := Issue{Message: ie.Message}
			if loc := ie.Location; loc != nil && loc.Line() > 0 {
				is.Line = loc.Line()
				// cel-go columns are 0-based; expose 1-based columns.
				is.Column = loc.Column() + 1
			}
			ce.Issues = append(ce.Issues, is)
		}
		if len(ce.Issues) == 0 {
			ce.Issues = append(ce.Issues, Issue{Message: iss.Err().Error()})
		}
		return nil, ce
	}
	out := ast.OutputType()
	if !out.IsExactType(cel.BoolType) && !out.IsDyn() {
		return nil, &CompileError{
			Expression: expr,
			Issues:     []Issue{{Message: "expression must evaluate to bool (got " + out.String() + ")"}},
		}
	}
	return ast, nil
}

// Evaluate compiles (cached per key+expr) and evaluates expr against act.
// Empty expr => (true, nil).
func (e *CELEvaluator) Evaluate(ctx context.Context, key ProgramKey, expr string, act Activation) (bool, error) {
	expr = strings.TrimSpace(expr)
	if expr == "" {
		return true, nil
	}
	prg, err := e.program(key, expr)
	if err != nil {
		return false, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	val, _, err := prg.ContextEval(ctx, buildActivation(act))
	if err != nil {
		return false, fmt.Errorf("%w: %v", ErrEvaluation, err)
	}
	b, ok := val.Value().(bool)
	if !ok {
		return false, fmt.Errorf("%w: expression returned %s, not bool", ErrEvaluation, val.Type().TypeName())
	}
	return b, nil
}

// program returns the cached program for (key, expr), compiling it at most once.
func (e *CELEvaluator) program(key ProgramKey, expr string) (cel.Program, error) {
	ck := cacheKey{program: key.String(), expr: expr}
	e.mu.RLock()
	prg, ok := e.programs[ck]
	e.mu.RUnlock()
	if ok {
		return prg, nil
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	if prg, ok := e.programs[ck]; ok {
		return prg, nil
	}
	ast, err := e.compile(expr)
	if err != nil {
		return nil, err
	}
	prg, err = e.env.Program(ast,
		cel.EvalOptions(cel.OptTrackState),
		cel.CostLimit(programCostLimit),
		cel.InterruptCheckFrequency(interruptCheckFrequency),
	)
	if err != nil {
		return nil, &CompileError{Expression: expr, Issues: []Issue{{Message: err.Error()}}}
	}
	e.programs[ck] = prg
	e.compiles.Add(1)
	return prg, nil
}

// buildActivation maps an Activation onto the declared CEL variables.
func buildActivation(act Activation) map[string]any {
	ectx := act.EntityContext
	if ectx == nil {
		ectx = map[string]any{}
	}
	roles := make([]any, 0, len(act.ActorRoles))
	for _, r := range act.ActorRoles {
		roles = append(roles, r)
	}
	return map[string]any{
		"ctx":     ectx,
		"doc":     valueOrEmpty(ectx, "doc"),
		"invoice": valueOrEmpty(ectx, "invoice"),
		// The actor binding always overrides any "actor" key in the context.
		"actor": map[string]any{"id": act.ActorID, "roles": roles},
	}
}

// valueOrEmpty returns m[k], or an empty map when the key is absent or null,
// so that has(doc.x) and short-circuiting work on missing objects.
func valueOrEmpty(m map[string]any, k string) any {
	if v, ok := m[k]; ok && v != nil {
		return v
	}
	return map[string]any{}
}
