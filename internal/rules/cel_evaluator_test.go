package rules

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

func newEval(t *testing.T) *CELEvaluator {
	t.Helper()
	e, err := NewCELEvaluator()
	require.NoError(t, err)
	return e
}

var testKey = ProgramKey{WorkflowID: "wf", Version: 1, TransitionID: "tr"}

func TestEvaluate(t *testing.T) {
	tests := []struct {
		name  string
		expr  string
		ectx  map[string]any
		roles []string
		want  bool
	}{
		{
			name: "doc flags true",
			expr: "doc.has_invoice == true && doc.has_bol == true",
			ectx: map[string]any{"doc": map[string]any{"has_invoice": true, "has_bol": true}},
			want: true,
		},
		{
			name: "doc flags one false",
			expr: "doc.has_invoice == true && doc.has_bol == true",
			ectx: map[string]any{"doc": map[string]any{"has_invoice": true, "has_bol": false}},
			want: false,
		},
		{
			name: "float64 amount compared with int literal",
			expr: "invoice.amount <= 100000",
			ectx: map[string]any{"invoice": map[string]any{"amount": float64(45000)}},
			want: true,
		},
		{
			name: "float64 amount above limit",
			expr: "invoice.amount <= 100000",
			ectx: map[string]any{"invoice": map[string]any{"amount": float64(100000.5)}},
			want: false,
		},
		{
			name: "missing invoice short-circuits via or",
			expr: "invoice.amount <= 100000 || doc.hs_verified == true",
			ectx: map[string]any{"doc": map[string]any{"hs_verified": true}},
			want: true,
		},
		{
			name: "has on absent doc",
			expr: "!has(doc.x)",
			ectx: nil,
			want: true,
		},
		{
			name: "has on null doc",
			expr: "has(doc.x)",
			ectx: map[string]any{"doc": nil},
			want: false,
		},
		{
			name:  "actor roles exists",
			expr:  `actor.roles.exists(r, r == "x")`,
			roles: []string{"a", "x"},
			want:  true,
		},
		{
			name:  "actor roles exists false",
			expr:  `actor.roles.exists(r, r == "x")`,
			roles: nil,
			want:  false,
		},
		{
			name: "actor binding overrides context actor",
			expr: `actor.id == "u1"`,
			ectx: map[string]any{"actor": map[string]any{"id": "spoofed"}},
			want: true,
		},
		{
			name: "ctx access to other top-level keys",
			expr: `ctx.region == "EU" && ctx.items.size() == 2`,
			ectx: map[string]any{"region": "EU", "items": []any{1.0, 2.0}},
			want: true,
		},
		{
			name: "ext strings available",
			expr: `doc.code.upperAscii() == "ABC"`,
			ectx: map[string]any{"doc": map[string]any{"code": "abc"}},
			want: true,
		},
		{
			name: "whitespace expression is true",
			expr: "   \n ",
			want: true,
		},
	}
	e := newEval(t)
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := e.Evaluate(context.Background(), testKey, tc.expr,
				Activation{EntityContext: tc.ectx, ActorID: "u1", ActorRoles: tc.roles})
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestCheck(t *testing.T) {
	e := newEval(t)
	require.NoError(t, e.Check(""))
	require.NoError(t, e.Check("  "))
	require.NoError(t, e.Check("doc.a == 1"))
	require.NoError(t, e.Check("doc.a"), "dyn output is accepted")
	require.NoError(t, e.Check(`ctx.x.startsWith("a")`))

	tests := []struct {
		name    string
		expr    string
		msg     string
		withLoc bool
	}{
		{name: "non-bool", expr: "1 + 2", msg: "expression must evaluate to bool"},
		{name: "string result", expr: `"abc"`, msg: "expression must evaluate to bool"},
		{name: "undeclared variable", expr: "undefined_var == 1", msg: "undefined_var", withLoc: true},
		{name: "syntax error", expr: "doc.a ==", withLoc: true},
		{name: "multi-line", expr: "doc.a == 1 &&\n  nope == 2", msg: "nope", withLoc: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := e.Check(tc.expr)
			require.Error(t, err)
			require.ErrorIs(t, err, ErrCompile)
			var ce *CompileError
			require.True(t, errors.As(err, &ce))
			require.Equal(t, strings.TrimSpace(tc.expr), ce.Expression)
			require.NotEmpty(t, ce.Issues)
			if tc.msg != "" {
				require.Contains(t, err.Error(), tc.msg)
			}
			if tc.withLoc {
				require.Positive(t, ce.Issues[0].Line)
				require.Positive(t, ce.Issues[0].Column)
			}
		})
	}

	err := e.Check("doc.a == 1 &&\n  nope == 2")
	var ce *CompileError
	require.True(t, errors.As(err, &ce))
	require.Equal(t, 2, ce.Issues[0].Line)
	require.Equal(t, 3, ce.Issues[0].Column) // 1-based
}

func TestEvaluateCompileError(t *testing.T) {
	e := newEval(t)
	for _, expr := range []string{"1 + 2", "undefined_var == 1"} {
		_, err := e.Evaluate(context.Background(), testKey, expr, Activation{})
		var ce *CompileError
		require.True(t, errors.As(err, &ce), expr)
		require.ErrorIs(t, err, ErrCompile)
		require.NotErrorIs(t, err, ErrEvaluation)
	}
	require.Zero(t, e.compiles.Load(), "failed compiles are not cached")
}

func TestEvaluateRuntimeErrors(t *testing.T) {
	e := newEval(t)
	tests := []struct {
		name string
		expr string
		ectx map[string]any
	}{
		{name: "missing ctx key", expr: "ctx.a.b == 1", ectx: map[string]any{}},
		{name: "dyn non-bool result", expr: "doc.a", ectx: map[string]any{"doc": map[string]any{"a": "str"}}},
		{name: "missing doc field", expr: "doc.nope == true"},
		{name: "type mismatch", expr: "doc.a > 1", ectx: map[string]any{"doc": map[string]any{"a": "str"}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := e.Evaluate(context.Background(), testKey, tc.expr, Activation{EntityContext: tc.ectx})
			require.False(t, got)
			require.ErrorIs(t, err, ErrEvaluation)
			require.NotErrorIs(t, err, ErrCompile)
		})
	}
}

func TestEvaluateCancelledContext(t *testing.T) {
	e := newEval(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	items := make([]any, 5000)
	for i := range items {
		items[i] = float64(i)
	}
	_, err := e.Evaluate(ctx, testKey, "ctx.items.all(i, i >= 0)", Activation{EntityContext: map[string]any{"items": items}})
	require.ErrorIs(t, err, ErrEvaluation)
}

func TestEvaluateCostLimit(t *testing.T) {
	e := newEval(t)
	items := make([]any, 400)
	for i := range items {
		items[i] = float64(i)
	}
	_, err := e.Evaluate(context.Background(), testKey,
		"ctx.items.all(i, ctx.items.all(j, i + j >= 0))",
		Activation{EntityContext: map[string]any{"items": items}})
	require.ErrorIs(t, err, ErrEvaluation)
	require.Contains(t, err.Error(), "cost")
}

func TestProgramCache(t *testing.T) {
	e := newEval(t)
	act := Activation{EntityContext: map[string]any{"doc": map[string]any{"a": 1.0}}}
	for range 5 {
		ok, err := e.Evaluate(context.Background(), testKey, "doc.a == 1", act)
		require.NoError(t, err)
		require.True(t, ok)
	}
	require.EqualValues(t, 1, e.compiles.Load())
	require.Len(t, e.programs, 1)

	// Surrounding whitespace maps to the same program.
	_, err := e.Evaluate(context.Background(), testKey, "  doc.a == 1 ", act)
	require.NoError(t, err)
	require.EqualValues(t, 1, e.compiles.Load())

	// Different expression under the same key compiles again.
	_, err = e.Evaluate(context.Background(), testKey, "doc.a == 2", act)
	require.NoError(t, err)
	require.EqualValues(t, 2, e.compiles.Load())

	// Same expression under a different key compiles again.
	other := ProgramKey{WorkflowID: "wf", Version: 2, TransitionID: "tr"}
	_, err = e.Evaluate(context.Background(), other, "doc.a == 1", act)
	require.NoError(t, err)
	require.EqualValues(t, 3, e.compiles.Load())
	require.Len(t, e.programs, 3)
}

func TestConcurrentEvaluate(t *testing.T) {
	e := newEval(t)
	var wg sync.WaitGroup
	errs := make(chan error, 64)
	for g := range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 50 {
				key := ProgramKey{WorkflowID: "wf", Version: 1, TransitionID: fmt.Sprintf("tr%d", i%4)}
				amount := float64(g*1000 + i)
				ok, err := e.Evaluate(context.Background(), key, "invoice.amount <= 100000",
					Activation{EntityContext: map[string]any{"invoice": map[string]any{"amount": amount}}, ActorID: "u"})
				if err != nil {
					errs <- err
					return
				}
				if !ok {
					errs <- fmt.Errorf("unexpected false for %v", amount)
					return
				}
				if err := e.Check("doc.x == 1"); err != nil {
					errs <- err
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	require.EqualValues(t, 4, e.compiles.Load())
}
