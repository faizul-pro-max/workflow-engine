package storetest

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/faizulg/workflow-engine/internal/domain"
	"github.com/faizulg/workflow-engine/internal/ids"
	"github.com/faizulg/workflow-engine/internal/ports"
)

// RunOutboxStore runs the outbox claim / lease / mark cases.
func RunOutboxStore(t *testing.T, f Factory) {
	runCases(t, f, []testCase{
		{"Outbox/ClaimDueOnly", testOutboxClaimDueOnly},
		{"Outbox/ClaimSetsLease", testOutboxClaimSetsLease},
		{"Outbox/LeaseExpiryReclaims", testOutboxLeaseExpiryReclaims},
		{"Outbox/BatchSizeAndOrder", testOutboxBatchSizeAndOrder},
		{"Outbox/ConcurrentClaimersNoDuplicates", testOutboxConcurrentClaimersNoDuplicates},
		{"Outbox/MarkSent", testOutboxMarkSent},
		{"Outbox/MarkRetry", testOutboxMarkRetry},
		{"Outbox/MarkFailed", testOutboxMarkFailed},
		{"Outbox/MarkRequiresProcessing", testOutboxMarkRequiresProcessing},
		{"Outbox/PayloadAndFields", testOutboxPayloadAndFields},
	})
}

const lease = 30 * time.Second

// seedMessages creates a definition and an instance whose CreateInstance call
// carries one PENDING message per nextRetryAt. Returns the messages in input order.
func seedMessages(t *testing.T, s ports.Store, nextRetryAt ...time.Time) []domain.OutboxMessage {
	t.Helper()
	ctx := t.Context()
	def := NewDefinition("wf-outbox", 1)
	require.NoError(t, s.CreateDefinition(ctx, def))
	inst := NewInstance(def)
	msgs := make([]domain.OutboxMessage, len(nextRetryAt))
	for i, at := range nextRetryAt {
		msgs[i] = NewMessage(inst.InstanceID, at)
	}
	require.NoError(t, s.CreateInstance(ctx, inst, NewAudit(inst), msgs))
	return msgs
}

func claimIDs(msgs []domain.OutboxMessage) []string {
	out := make([]string, len(msgs))
	for i, m := range msgs {
		out[i] = m.MessageID
	}
	return out
}

func claim(t *testing.T, s ports.Store, batch int, now time.Time) []domain.OutboxMessage {
	t.Helper()
	got, err := s.ClaimPending(t.Context(), batch, lease, now)
	require.NoError(t, err)
	return got
}

func getMessage(t *testing.T, s ports.Store, id string) domain.OutboxMessage {
	t.Helper()
	m, err := s.GetOutboxMessage(t.Context(), id)
	require.NoError(t, err)
	requireMessageUTC(t, m)
	return m
}

func testOutboxClaimDueOnly(t *testing.T, f Factory) {
	s := f(t)
	msgs := seedMessages(t, s, At(0), At(time.Hour), At(time.Minute))
	now := At(time.Minute) // next_retry_at == now is due

	got := claim(t, s, 10, now)
	require.Equal(t, []string{msgs[0].MessageID, msgs[2].MessageID}, claimIDs(got))
	require.Equal(t, domain.OutboxPending, getMessage(t, s, msgs[1].MessageID).Status)
	require.Empty(t, claim(t, s, 10, now))
}

func testOutboxClaimSetsLease(t *testing.T, f Factory) {
	s := f(t)
	msgs := seedMessages(t, s, At(0))
	now := At(5 * time.Minute)

	got := claim(t, s, 10, now)
	require.Len(t, got, 1)
	for _, m := range []domain.OutboxMessage{got[0], getMessage(t, s, msgs[0].MessageID)} {
		requireMessageUTC(t, m)
		require.Equal(t, domain.OutboxProcessing, m.Status)
		require.NotNil(t, m.LockedUntil)
		require.True(t, now.Add(lease).Equal(*m.LockedUntil), "locked_until %s, want %s", m.LockedUntil, now.Add(lease))
		require.True(t, now.Equal(m.UpdatedAt), "updated_at %s, want %s", m.UpdatedAt, now)
		require.Equal(t, 0, m.Attempts, "claiming must not count as an attempt")
	}
	require.Empty(t, claim(t, s, 10, now), "a leased message must not be claimed again within the lease")
	require.Empty(t, claim(t, s, 10, now.Add(lease-time.Millisecond)))
}

func testOutboxLeaseExpiryReclaims(t *testing.T, f Factory) {
	s := f(t)
	msgs := seedMessages(t, s, At(0))
	now := At(5 * time.Minute)
	require.Len(t, claim(t, s, 10, now), 1)

	later := now.Add(lease + time.Millisecond)
	got := claim(t, s, 10, later)
	require.Equal(t, []string{msgs[0].MessageID}, claimIDs(got))
	require.Equal(t, domain.OutboxProcessing, got[0].Status)
	require.NotNil(t, got[0].LockedUntil)
	require.True(t, later.Add(lease).Equal(*got[0].LockedUntil), "lease must be renewed from the new now")
	require.Empty(t, claim(t, s, 10, later))
}

func testOutboxBatchSizeAndOrder(t *testing.T, f Factory) {
	s := f(t)
	msgs := seedMessages(t, s, At(4*time.Second), At(1*time.Second), At(5*time.Second), At(2*time.Second), At(3*time.Second))
	now := At(time.Minute)

	first := claim(t, s, 3, now)
	require.Equal(t, []string{msgs[1].MessageID, msgs[3].MessageID, msgs[4].MessageID}, claimIDs(first))
	second := claim(t, s, 3, now)
	require.Equal(t, []string{msgs[0].MessageID, msgs[2].MessageID}, claimIDs(second))
	require.Empty(t, claim(t, s, 3, now))
}

func testOutboxConcurrentClaimersNoDuplicates(t *testing.T, f Factory) {
	s, ctx := f(t), t.Context()
	const total, workers, batch = 50, 8, 5
	due := make([]time.Time, total)
	for i := range due {
		due[i] = At(time.Duration(i) * time.Millisecond)
	}
	msgs := seedMessages(t, s, due...)
	now := At(time.Hour)

	var (
		mu     sync.Mutex
		counts = map[string]int{}
		errs   []error
		wg     sync.WaitGroup
	)
	start := make(chan struct{})
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for range total { // bounded loop; normally exits on an empty batch
				got, err := s.ClaimPending(ctx, batch, time.Hour, now)
				mu.Lock()
				if err != nil {
					errs = append(errs, err)
				}
				for _, m := range got {
					counts[m.MessageID]++
				}
				mu.Unlock()
				if err != nil || len(got) == 0 {
					return
				}
				if len(got) > batch {
					mu.Lock()
					errs = append(errs, errBatchTooLarge)
					mu.Unlock()
					return
				}
			}
		}()
	}
	close(start)
	wg.Wait()
	require.Empty(t, errs)

	// A worker may have stopped on an empty batch while others still held row
	// locks; drain whatever is left (single claimer) before checking the union.
	for {
		got := claim(t, s, batch, now)
		if len(got) == 0 {
			break
		}
		for _, m := range got {
			counts[m.MessageID]++
		}
	}
	require.Len(t, counts, total, "every message must be claimed")
	for _, m := range msgs {
		require.Equal(t, 1, counts[m.MessageID], "message %s claimed %d times", m.MessageID, counts[m.MessageID])
	}
}

var errBatchTooLarge = errors.New("ClaimPending returned more than batchSize messages")

func testOutboxMarkSent(t *testing.T, f Factory) {
	s, ctx := f(t), t.Context()
	msgs := seedMessages(t, s, At(0))
	now := At(time.Minute)
	require.Len(t, claim(t, s, 10, now), 1)

	sentAt := now.Add(time.Second)
	require.NoError(t, s.MarkSent(ctx, msgs[0].MessageID, sentAt))
	m := getMessage(t, s, msgs[0].MessageID)
	require.Equal(t, domain.OutboxSent, m.Status)
	require.Equal(t, 1, m.Attempts)
	require.Nil(t, m.LockedUntil)
	require.True(t, sentAt.Equal(m.UpdatedAt))

	require.Empty(t, claim(t, s, 10, now.Add(lease+time.Second)))
	require.Empty(t, claim(t, s, 10, At(365*24*time.Hour)), "a SENT message is never claimed again")
}

func testOutboxMarkRetry(t *testing.T, f Factory) {
	s, ctx := f(t), t.Context()
	msgs := seedMessages(t, s, At(0))
	now := At(time.Minute)
	require.Len(t, claim(t, s, 10, now), 1)

	retryAt := now.Add(10 * time.Minute)
	require.NoError(t, s.MarkRetry(ctx, msgs[0].MessageID, retryAt, "HTTP 503", now.Add(time.Second)))
	m := getMessage(t, s, msgs[0].MessageID)
	require.Equal(t, domain.OutboxPending, m.Status)
	require.Equal(t, 1, m.Attempts)
	require.Equal(t, "HTTP 503", m.LastError)
	require.Nil(t, m.LockedUntil)
	require.True(t, retryAt.Equal(m.NextRetryAt))
	require.True(t, now.Add(time.Second).Equal(m.UpdatedAt))

	require.Empty(t, claim(t, s, 10, retryAt.Add(-time.Millisecond)), "not claimable before next_retry_at")
	got := claim(t, s, 10, retryAt.Add(time.Millisecond))
	require.Equal(t, []string{msgs[0].MessageID}, claimIDs(got))
	require.Equal(t, 1, got[0].Attempts)

	// A second round accumulates attempts.
	require.NoError(t, s.MarkRetry(ctx, msgs[0].MessageID, retryAt.Add(time.Hour), "timeout", retryAt.Add(time.Second)))
	m = getMessage(t, s, msgs[0].MessageID)
	require.Equal(t, 2, m.Attempts)
	require.Equal(t, "timeout", m.LastError)
}

func testOutboxMarkFailed(t *testing.T, f Factory) {
	s, ctx := f(t), t.Context()
	msgs := seedMessages(t, s, At(0))
	now := At(time.Minute)
	require.Len(t, claim(t, s, 10, now), 1)

	require.NoError(t, s.MarkFailed(ctx, msgs[0].MessageID, "HTTP 400: bad request", now.Add(time.Second)))
	m := getMessage(t, s, msgs[0].MessageID)
	require.Equal(t, domain.OutboxFailed, m.Status)
	require.Equal(t, 1, m.Attempts)
	require.Equal(t, "HTTP 400: bad request", m.LastError)
	require.Nil(t, m.LockedUntil)

	require.Empty(t, claim(t, s, 10, now.Add(lease+time.Second)))
	require.Empty(t, claim(t, s, 10, At(365*24*time.Hour)), "a FAILED message is never claimed again")
}

func testOutboxMarkRequiresProcessing(t *testing.T, f Factory) {
	s, ctx := f(t), t.Context()
	msgs := seedMessages(t, s, At(0), At(0))
	pending, sent := msgs[0].MessageID, msgs[1].MessageID
	now := At(time.Minute)

	// Claim exactly one of the two due messages and mark it SENT; the other stays PENDING.
	got, err := s.ClaimPending(ctx, 1, lease, now)
	require.NoError(t, err)
	require.Len(t, got, 1)
	if got[0].MessageID != sent {
		pending, sent = sent, pending
	}
	require.NoError(t, s.MarkSent(ctx, sent, now))

	unknown := ids.New(ids.PrefixMessage)
	for _, id := range []string{pending, sent, unknown} {
		require.ErrorIs(t, s.MarkSent(ctx, id, now), ports.ErrNotFound, "MarkSent %s", id)
		require.ErrorIs(t, s.MarkRetry(ctx, id, now, "x", now), ports.ErrNotFound, "MarkRetry %s", id)
		require.ErrorIs(t, s.MarkFailed(ctx, id, "x", now), ports.ErrNotFound, "MarkFailed %s", id)
	}

	p := getMessage(t, s, pending)
	require.Equal(t, domain.OutboxPending, p.Status)
	require.Equal(t, 0, p.Attempts, "a rejected Mark* must not change the message")
	sm := getMessage(t, s, sent)
	require.Equal(t, domain.OutboxSent, sm.Status)
	require.Equal(t, 1, sm.Attempts)
	_, err = s.GetOutboxMessage(ctx, unknown)
	require.ErrorIs(t, err, ports.ErrNotFound)
}

func testOutboxPayloadAndFields(t *testing.T, f Factory) {
	s, ctx := f(t), t.Context()
	def := NewDefinition("wf-payload", 1)
	require.NoError(t, s.CreateDefinition(ctx, def))
	inst := NewInstance(def)
	msg := NewMessage(inst.InstanceID, At(0))
	msg.EventType = domain.EventTransitionCompleted
	msg.MaxAttempts = 5
	msg.Payload = []byte(`{"event_id":"` + msg.MessageID + `","event_type":"workflow.transition.completed",` +
		`"instance":{"instance_id":"` + inst.InstanceID + `","version":2,"status":"ACTIVE"},` +
		`"actor":{"id":"bob","roles":["checker"]},"approval":{"strategy":"QUORUM","approve_count":2,"required_approvals":2,"remaining_approvals":0},` +
		`"post_action":{"type":"WEBHOOK","target":"invoice.approved","config":{"nested":{"a":[1,2.5,"x",null,true]}}},` +
		`"unicode":"Zoë – ✓"}`)
	require.NoError(t, s.CreateInstance(ctx, inst, NewAudit(inst), []domain.OutboxMessage{msg}))

	got := getMessage(t, s, msg.MessageID)
	requireSameMessage(t, msg, got)
	require.Equal(t, 5, got.MaxAttempts)
	require.Equal(t, inst.InstanceID, got.InstanceID)
	require.Equal(t, domain.EventTransitionCompleted, got.EventType)
	require.Equal(t, 0, got.Attempts)
	require.Nil(t, got.LockedUntil)
	require.Empty(t, got.LastError)

	claimed := claim(t, s, 10, At(time.Minute))
	require.Len(t, claimed, 1)
	require.JSONEq(t, string(msg.Payload), string(claimed[0].Payload))
	require.Equal(t, 5, claimed[0].MaxAttempts)
	require.Equal(t, inst.InstanceID, claimed[0].InstanceID)
	want := msg
	want.Status = domain.OutboxProcessing
	want.LockedUntil = ptrTime(At(time.Minute).Add(lease))
	want.UpdatedAt = At(time.Minute)
	requireSameMessage(t, want, claimed[0])
}
