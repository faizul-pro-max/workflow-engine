package memory_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/faizulg/workflow-engine/internal/adapters/memory"
	"github.com/faizulg/workflow-engine/internal/domain"
	"github.com/faizulg/workflow-engine/internal/ports"
	"github.com/faizulg/workflow-engine/internal/storetest"
)

func TestStoreContract(t *testing.T) {
	storetest.Run(t, func(t *testing.T) ports.Store { return memory.New() })
}

// TestDeepCopies verifies that neither inputs nor returned values alias stored state.
func TestDeepCopies(t *testing.T) {
	ctx := t.Context()
	s := memory.New()
	require.NoError(t, s.Init(ctx))
	require.NoError(t, s.Ping(ctx))

	def := storetest.NewDefinition("wf", 1)
	require.NoError(t, s.CreateDefinition(ctx, def))
	def.States[1].Meta["ui"].(map[string]any)["x"] = -1.0
	def.Transitions[1].AllowedRoles[0] = "hacker"
	got, err := s.GetDefinition(ctx, "wf", 1)
	require.NoError(t, err)
	require.Equal(t, 120.5, got.States[1].Meta["ui"].(map[string]any)["x"])
	require.Equal(t, "checker", got.Transitions[1].AllowedRoles[0])
	got.Transitions[1].PostActions[0].Config["headers"] = nil
	again, err := s.GetDefinition(ctx, "wf", 1)
	require.NoError(t, err)
	require.NotNil(t, again.Transitions[1].PostActions[0].Config["headers"])

	inst := storetest.NewInstance(storetest.NewDefinition("wf", 1))
	msg := storetest.NewMessage(inst.InstanceID, storetest.BaseTime)
	require.NoError(t, s.CreateInstance(ctx, inst, storetest.NewAudit(inst), []domain.OutboxMessage{msg}))
	inst.EntityContext["doc"].(map[string]any)["amount"] = 0.0
	msg.Payload[0] = 'X'

	gi, err := s.GetInstance(ctx, inst.InstanceID)
	require.NoError(t, err)
	require.Equal(t, 1250.75, gi.EntityContext["doc"].(map[string]any)["amount"])
	gi.EntityContext["ratio"] = 9.0

	vote := storetest.NewVote(gi, "r1", "bob", storetest.BaseTime)
	next := gi
	res, err := s.CommitTransition(ctx, ports.TransitionCommit{
		ExpectedVersion: gi.Version, Instance: next, AppendedVote: &vote,
		Audit: storetest.NewAudit(gi),
	})
	require.NoError(t, err)
	vote.Roles[0] = "hacker"
	res.Votes[0].Roles[0] = "hacker"
	gi2, err := s.GetInstance(ctx, inst.InstanceID)
	require.NoError(t, err)
	require.Equal(t, "checker", gi2.Votes[0].Roles[0])
	require.Equal(t, 9.0, gi2.EntityContext["ratio"], "committed context is persisted")

	gm, err := s.GetOutboxMessage(ctx, msg.MessageID)
	require.NoError(t, err)
	require.Equal(t, byte('{'), gm.Payload[0])
	gm.Payload[0] = 'Y'
	claimed, err := s.ClaimPending(ctx, 10, time.Minute, storetest.At(time.Minute))
	require.NoError(t, err)
	require.Len(t, claimed, 1)
	require.Equal(t, byte('{'), claimed[0].Payload[0])
	*claimed[0].LockedUntil = time.Time{}
	gm, err = s.GetOutboxMessage(ctx, msg.MessageID)
	require.NoError(t, err)
	require.False(t, gm.LockedUntil.IsZero())

	require.NoError(t, s.Close(ctx))
}

func TestNonJSONContextRejected(t *testing.T) {
	ctx := t.Context()
	s := memory.New()
	def := storetest.NewDefinition("wf", 1)
	require.NoError(t, s.CreateDefinition(ctx, def))
	inst := storetest.NewInstance(def)
	inst.EntityContext = map[string]any{"ch": make(chan int)}
	require.Error(t, s.CreateInstance(ctx, inst, storetest.NewAudit(inst), nil))
	_, err := s.GetInstance(ctx, inst.InstanceID)
	require.ErrorIs(t, err, ports.ErrNotFound)
}
