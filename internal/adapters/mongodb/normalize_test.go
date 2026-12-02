package mongodb

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/faizulg/workflow-engine/internal/domain"
)

// jsonRoundTrip returns what encoding/json produces for v (the contract's notion of equality).
func jsonRoundTrip(t *testing.T, v map[string]any) map[string]any {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	var out map[string]any
	require.NoError(t, json.Unmarshal(b, &out))
	return out
}

// bsonRoundTrip marshals v and decodes it into out with the same decode options the
// client is configured with (DefaultDocumentMap, BinaryAsSlice).
func bsonRoundTrip(t *testing.T, v any, out any) {
	t.Helper()
	b, err := bson.Marshal(v)
	require.NoError(t, err)
	dec := bson.NewDecoder(bson.NewDocumentReader(bytes.NewReader(b)))
	dec.DefaultDocumentMap()
	dec.BinaryAsSlice()
	require.NoError(t, dec.Decode(out))
}

func TestNormalizeBSONTypes(t *testing.T) {
	ts := time.Date(2026, 1, 2, 3, 4, 5, 6_000_000, time.FixedZone("X", 3600))
	oid := bson.NewObjectID()
	in := map[string]any{
		"d":    bson.D{{Key: "a", Value: int32(1)}, {Key: "b", Value: bson.A{int64(2), "x"}}},
		"m":    bson.M{"n": bson.M{"k": true}},
		"arr":  bson.A{bson.D{{Key: "z", Value: nil}}, 1.5},
		"i":    int32(7),
		"l":    int64(8),
		"n":    int(9),
		"f32":  float32(0.5),
		"dt":   bson.NewDateTimeFromTime(ts),
		"t":    ts,
		"oid":  oid,
		"null": bson.Null{},
		"bin":  bson.Binary{Subtype: 0, Data: []byte("hi")},
		"s":    "str",
		"b":    false,
		"nil":  nil,
	}
	got := normalizeMap(in)
	require.Equal(t, map[string]any{
		"d":    map[string]any{"a": 1.0, "b": []any{2.0, "x"}},
		"m":    map[string]any{"n": map[string]any{"k": true}},
		"arr":  []any{map[string]any{"z": nil}, 1.5},
		"i":    7.0,
		"l":    8.0,
		"n":    9.0,
		"f32":  0.5,
		"dt":   ts.UTC().Truncate(time.Millisecond),
		"t":    ts.UTC(),
		"oid":  oid.Hex(),
		"null": nil,
		"bin":  []byte("hi"),
		"s":    "str",
		"b":    false,
		"nil":  nil,
	}, got)
	require.Equal(t, time.UTC, got["t"].(time.Time).Location())
}

func TestNormalizeNilAndEmpty(t *testing.T) {
	require.Nil(t, normalizeMap(nil))
	got := normalizeMap(map[string]any{})
	require.NotNil(t, got)
	require.Empty(t, got)
	require.Nil(t, normalize(nil))
	require.Equal(t, []any{}, normalize(bson.A{}))
}

func TestEntityContextBSONRoundTripIsJSONEquivalent(t *testing.T) {
	ctx := jsonRoundTrip(t, map[string]any{
		"invoice": map[string]any{"amount": 125000.5, "currency": "USD", "lines": []any{
			map[string]any{"sku": "a", "qty": 2}, map[string]any{"sku": "b", "qty": 1.25},
		}},
		"flags":  []any{true, false, nil, "x", 3},
		"nested": map[string]any{"deep": map[string]any{"deeper": map[string]any{}}},
		"null":   nil,
		"int":    100000,
	})
	now := time.Now().UTC().Truncate(time.Millisecond)
	in := domain.WorkflowInstance{
		InstanceID: "inst_1", TenantID: "t", EntityType: "invoice", EntityID: "e1",
		WorkflowID: "wf", WorkflowVersion: 2, CurrentState: "s", Status: domain.StatusActive,
		Version: 1, StateSeq: 3, CreatedBy: "u", EntityContext: ctx, CreatedAt: now, UpdatedAt: now,
	}
	var doc instanceDoc
	bsonRoundTrip(t, toInstanceDoc(in), &doc)
	out := fromInstanceDoc(doc, nil)
	require.Equal(t, in, out)
	require.Equal(t, time.UTC, out.CreatedAt.Location())

	// Raw ints (not JSON-normalized) still come back as float64.
	in.EntityContext = map[string]any{"n": 5, "l": int64(6), "inner": map[string]any{"k": int32(7)}}
	doc = instanceDoc{}
	bsonRoundTrip(t, toInstanceDoc(in), &doc)
	require.Equal(t, map[string]any{"n": 5.0, "l": 6.0, "inner": map[string]any{"k": 7.0}},
		fromInstanceDoc(doc, nil).EntityContext)

	// nil context stays nil.
	in.EntityContext = nil
	doc = instanceDoc{}
	bsonRoundTrip(t, toInstanceDoc(in), &doc)
	require.Nil(t, fromInstanceDoc(doc, nil).EntityContext)
}

func TestDefinitionBSONRoundTrip(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Millisecond)
	def := domain.WorkflowDefinition{
		WorkflowID: "wf", TenantID: "t", Version: 3, Name: "n", InitialState: "a",
		States: []domain.StateSpec{
			{ID: "a", Label: "A", Type: domain.StateInitial, Category: "c",
				Meta: jsonRoundTrip(t, map[string]any{"x": map[string]any{"y": []any{1, "z"}}})},
			{ID: "b", Label: "B", Type: domain.StateFinal},
		},
		Transitions: []domain.TransitionSpec{{
			ID: "t1", Name: "T1", From: "a", To: "b", AllowedRoles: []string{"r1", "r2"},
			GuardExpression: "doc.x > 1",
			ApprovalConfig: domain.ApprovalConfig{Required: true, Strategy: domain.ApprovalQuorum, MinApprovals: 2,
				PreventSelfApproval: true, EligibleCount: 3, RejectState: "a"},
			PostActions: []domain.PostActionSpec{{Type: domain.PostActionWebhook, Target: "evt",
				Config: jsonRoundTrip(t, map[string]any{"h": map[string]any{"k": "v"}, "n": 1})}},
		}},
		CreatedAt: now,
	}
	var doc definitionDoc
	bsonRoundTrip(t, toDefinitionDoc(def), &doc)
	require.Equal(t, "wf:3", doc.ID)
	require.Equal(t, def, fromDefinitionDoc(doc))
}

func TestVoteAuditOutboxBSONRoundTrip(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Millisecond)
	v := domain.ApprovalVote{VoteID: "vote_1", InstanceID: "i", TransitionID: "t", FromState: "a", RoundKey: "a:t:1:0",
		ActorID: "u", Roles: []string{"r"}, Decision: domain.VoteApprove, Comment: "ok", VotedAt: now}
	var vd voteDoc
	bsonRoundTrip(t, toVoteDoc(v), &vd)
	require.Equal(t, v, fromVoteDoc(vd))

	a := domain.AuditEntry{EventID: "evt_1", InstanceID: "i", WorkflowID: "wf", Version: 1, TransitionID: "t",
		FromState: "a", ToState: "b", ActorID: "u", Action: domain.AuditActionTransitioned, Outcome: "ACTIVE",
		Details: jsonRoundTrip(t, map[string]any{"k": []any{1, map[string]any{"x": nil}}}), OccurredAt: now}
	var ad auditDoc
	bsonRoundTrip(t, toAuditDoc(a), &ad)
	require.Equal(t, a, fromAuditDoc(ad))

	lu := now.Add(time.Minute)
	payload := []byte(`{"z":1,"a":[1,2],"event_id":"msg_1"}`)
	m := domain.OutboxMessage{MessageID: "msg_1", InstanceID: "i", EventType: "e", Payload: payload,
		Status: domain.OutboxProcessing, Attempts: 2, MaxAttempts: 8, NextRetryAt: now, LockedUntil: &lu,
		LastError: "boom", CreatedAt: now, UpdatedAt: now}
	var od outboxDoc
	bsonRoundTrip(t, toOutboxDoc(m), &od)
	got := fromOutboxDoc(od)
	require.Equal(t, m, got)
	require.Equal(t, string(payload), string(got.Payload)) // exact bytes preserved

	m.LockedUntil = nil
	od = outboxDoc{}
	bsonRoundTrip(t, toOutboxDoc(m), &od)
	require.Nil(t, fromOutboxDoc(od).LockedUntil)
}
