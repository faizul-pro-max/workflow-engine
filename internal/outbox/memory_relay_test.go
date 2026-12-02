package outbox

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/faizulg/workflow-engine/internal/adapters/memory"
	"github.com/faizulg/workflow-engine/internal/domain"
)

// seedMemory creates a definition + instance whose creation enqueues msgs.
func seedMemory(t *testing.T, msgs ...domain.OutboxMessage) *memory.Store {
	t.Helper()
	ctx := context.Background()
	s := memory.New()
	require.NoError(t, s.Init(ctx))
	require.NoError(t, s.CreateDefinition(ctx, domain.WorkflowDefinition{
		WorkflowID: "wf", Version: 1, InitialState: "a", CreatedAt: t0,
		States:      []domain.StateSpec{{ID: "a", Label: "A", Type: domain.StateInitial}, {ID: "b", Label: "B", Type: domain.StateFinal}},
		Transitions: []domain.TransitionSpec{{ID: "t", Name: "T", From: "a", To: "b", AllowedRoles: []string{"r"}}},
	}))
	require.NoError(t, s.CreateInstance(ctx,
		domain.WorkflowInstance{InstanceID: "inst_1", WorkflowID: "wf", WorkflowVersion: 1, CurrentState: "a",
			Status: domain.StatusActive, Version: 1, CreatedBy: "u", CreatedAt: t0, UpdatedAt: t0},
		domain.AuditEntry{EventID: "evt_1", InstanceID: "inst_1", WorkflowID: "wf", Version: 1, ToState: "a",
			ActorID: "u", Action: domain.AuditActionCreated, Outcome: string(domain.StatusActive), OccurredAt: t0},
		msgs))
	return s
}

func TestRelayWithMemoryStore(t *testing.T) {
	ctx := context.Background()
	store := seedMemory(t, newMsg("msg_ok", 0, 8), newMsg("msg_bad", 0, 2))
	clk := &fakeClock{t: t0}
	rc, srv := newReceiver(t, 200)
	r := NewRelay(store, &WebhookSender{URL: srv.URL, Secret: testSecret}, relayCfg(), clk.Now, discardLogger())

	// First round: everything succeeds.
	n, err := r.ProcessOnce(ctx)
	require.NoError(t, err)
	require.Equal(t, 2, n)
	for _, g := range rc.all() {
		require.True(t, Verify(testSecret, g.body, g.header.Get("X-Signature-256")))
	}
	m, err := store.GetOutboxMessage(ctx, "msg_ok")
	require.NoError(t, err)
	require.Equal(t, domain.OutboxSent, m.Status)
	require.Equal(t, 1, m.Attempts)
}

func TestRelayWithMemoryStoreRetryAndFail(t *testing.T) {
	ctx := context.Background()
	store := seedMemory(t, newMsg("msg_a", 0, 2))
	clk := &fakeClock{t: t0}
	_, srv := newReceiver(t, 500)
	r := NewRelay(store, &WebhookSender{URL: srv.URL, Secret: testSecret}, relayCfg(), clk.Now, discardLogger())

	_, err := r.ProcessOnce(ctx)
	require.NoError(t, err)
	m, err := store.GetOutboxMessage(ctx, "msg_a")
	require.NoError(t, err)
	require.Equal(t, domain.OutboxPending, m.Status)
	require.Equal(t, 1, m.Attempts)
	require.True(t, m.NextRetryAt.After(t0))

	clk.Add(time.Minute)
	_, err = r.ProcessOnce(ctx)
	require.NoError(t, err)
	m, err = store.GetOutboxMessage(ctx, "msg_a")
	require.NoError(t, err)
	require.Equal(t, domain.OutboxFailed, m.Status)
	require.Equal(t, 2, m.Attempts)
	require.Contains(t, m.LastError, "HTTP 500")
}

func TestRelayWithMemoryStoreLeaseExpiry(t *testing.T) {
	ctx := context.Background()
	store := seedMemory(t, newMsg("msg_a", 0, 8))
	clk := &fakeClock{t: t0}
	cfg := relayCfg()
	_, err := store.ClaimPending(ctx, 10, cfg.LeaseDuration, clk.Now()) // crashed relay
	require.NoError(t, err)
	rc, srv := newReceiver(t, 200)
	r := NewRelay(store, &WebhookSender{URL: srv.URL, Secret: testSecret}, cfg, clk.Now, discardLogger())
	n, err := r.ProcessOnce(ctx)
	require.NoError(t, err)
	require.Zero(t, n)
	clk.Add(cfg.LeaseDuration)
	n, err = r.ProcessOnce(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	require.Len(t, rc.all(), 1)
	m, err := store.GetOutboxMessage(ctx, "msg_a")
	require.NoError(t, err)
	require.Equal(t, domain.OutboxSent, m.Status)
}
