// Package storetest is the shared, vendor-neutral contract test suite for
// ports.Store implementations. Every adapter (memory, postgres, mongodb) runs
// it through Run with a Factory, so all of them are verified against identical
// behaviour.
//
// Every subtest calls the factory itself and therefore runs against a fresh,
// empty store. All fixture times are UTC and truncated to milliseconds. Maps
// (entity_context, meta, details, config) are compared after a JSON round-trip,
// and outbox payloads are compared semantically (JSON unmarshal + deep equal).
package storetest

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/faizulg/workflow-engine/internal/domain"
	"github.com/faizulg/workflow-engine/internal/ports"
)

// Factory returns a FRESH, EMPTY, Init()-ed store; cleanup registered via t.Cleanup.
type Factory func(t *testing.T) ports.Store

// Run runs the complete contract suite.
func Run(t *testing.T, f Factory) {
	t.Run("WorkflowStore", func(t *testing.T) { RunWorkflowStore(t, f) })
	t.Run("OutboxStore", func(t *testing.T) { RunOutboxStore(t, f) })
}

type testCase struct {
	name string
	fn   func(t *testing.T, f Factory)
}

func runCases(t *testing.T, f Factory, cases []testCase) {
	t.Helper()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) { c.fn(t, f) })
	}
}

// ---------------------------------------------------------------------------
// Comparison helpers

// normalize turns v into its JSON tree and drops nulls and empty containers, so
// nil-vs-empty differences between adapters do not matter. Times are compared
// through their RFC 3339 encoding, which also exposes non-UTC locations.
func normalize(t *testing.T, v any) any {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	var out any
	require.NoError(t, json.Unmarshal(b, &out))
	return prune(out)
}

func prune(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, e := range x {
			if p := prune(e); p != nil {
				out[k] = p
			}
		}
		if len(out) == 0 {
			return nil
		}
		return out
	case []any:
		if len(x) == 0 {
			return nil
		}
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = prune(e)
		}
		return out
	}
	return v
}

func requireSame(t *testing.T, want, got any, msgAndArgs ...any) {
	t.Helper()
	require.Equal(t, normalize(t, want), normalize(t, got), msgAndArgs...)
}

// jsonMap returns m after a JSON round-trip, with nil and empty treated alike.
func jsonMap(t *testing.T, m map[string]any) map[string]any {
	t.Helper()
	if len(m) == 0 {
		return map[string]any{}
	}
	b, err := json.Marshal(m)
	require.NoError(t, err)
	var out map[string]any
	require.NoError(t, json.Unmarshal(b, &out))
	return out
}

// requireSameMap compares maps exactly after a JSON round-trip (nulls and empty
// containers inside the map are significant).
func requireSameMap(t *testing.T, want, got map[string]any, msgAndArgs ...any) {
	t.Helper()
	require.Equal(t, jsonMap(t, want), jsonMap(t, got), msgAndArgs...)
}

func requireUTC(t *testing.T, field string, ts time.Time) {
	t.Helper()
	require.Equal(t, time.UTC, ts.Location(), "%s must be returned in UTC, got %s", field, ts)
}

func requireInstanceUTC(t *testing.T, inst domain.WorkflowInstance) {
	t.Helper()
	requireUTC(t, "instance.created_at", inst.CreatedAt)
	requireUTC(t, "instance.updated_at", inst.UpdatedAt)
	for _, v := range inst.Votes {
		requireUTC(t, "vote.voted_at", v.VotedAt)
	}
}

func requireMessageUTC(t *testing.T, m domain.OutboxMessage) {
	t.Helper()
	requireUTC(t, "outbox.next_retry_at", m.NextRetryAt)
	requireUTC(t, "outbox.created_at", m.CreatedAt)
	requireUTC(t, "outbox.updated_at", m.UpdatedAt)
	if m.LockedUntil != nil {
		requireUTC(t, "outbox.locked_until", *m.LockedUntil)
	}
}

// requireSameInstance compares two instances field by field (entity_context exactly).
func requireSameInstance(t *testing.T, want, got domain.WorkflowInstance, msgAndArgs ...any) {
	t.Helper()
	requireSameMap(t, want.EntityContext, got.EntityContext, msgAndArgs...)
	requireSame(t, want, got, msgAndArgs...)
}

// requireSameMessage compares two messages, the payload semantically.
func requireSameMessage(t *testing.T, want, got domain.OutboxMessage, msgAndArgs ...any) {
	t.Helper()
	require.JSONEq(t, string(want.Payload), string(got.Payload), msgAndArgs...)
	w, g := want, got
	w.Payload, g.Payload = nil, nil
	requireSame(t, w, g, msgAndArgs...)
}

func ptrTime(ts time.Time) *time.Time { return &ts }
