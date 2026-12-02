package outbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/faizulg/workflow-engine/internal/domain"
)

var testSecret = []byte("dev-secret")

func discardLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// --- signature ---

func TestSignKnownVector(t *testing.T) {
	// RFC 4231 test case 2.
	got := Sign([]byte("Jefe"), []byte("what do ya want for nothing?"))
	require.Equal(t, "sha256=5bdcc146bf60754e6a042426089575c75a003f089d2739839dec58b964ec3843", got)
}

func TestVerify(t *testing.T) {
	body := []byte(`{"event_id":"msg_1"}`)
	sig := Sign(testSecret, body)
	require.True(t, Verify(testSecret, body, sig))
	require.False(t, Verify([]byte("other"), body, sig))
	require.False(t, Verify(testSecret, []byte(`{"event_id":"msg_2"}`), sig))
	require.False(t, Verify(testSecret, body, strings.TrimPrefix(sig, "sha256=")))
	require.False(t, Verify(testSecret, body, "sha256=zz"))
	require.False(t, Verify(testSecret, body, ""))
	require.False(t, Verify(testSecret, body, "sha1="+strings.TrimPrefix(sig, "sha256=")))
}

// --- backoff ---

func TestBackoff(t *testing.T) {
	base, max := time.Second, 5*time.Minute
	zero := func() float64 { return 0 }
	require.Equal(t, 1*time.Second, Backoff(1, base, max, zero))
	require.Equal(t, 2*time.Second, Backoff(2, base, max, zero))
	require.Equal(t, 4*time.Second, Backoff(3, base, max, zero))
	require.Equal(t, 1*time.Second, Backoff(0, base, max, zero))
	require.Equal(t, max, Backoff(20, base, max, zero))
	require.Equal(t, max, Backoff(1000, base, max, zero))
	require.Equal(t, 256990*time.Millisecond, Backoff(9, base, max, func() float64 { return 0.99 }))
	require.Equal(t, max, Backoff(10, base, max, func() float64 { return 0.99 }))
	require.Equal(t, 1500*time.Millisecond, Backoff(1, base, max, func() float64 { return 0.5 }))
	require.Equal(t, 1*time.Second, Backoff(1, base, max, nil))
	for attempt := 1; attempt <= 12; attempt++ {
		for i := 0; i < 50; i++ {
			d := Backoff(attempt, base, max, nil)
			exp := base << (attempt - 1)
			if exp > max {
				exp = max
			}
			require.GreaterOrEqual(t, d, exp)
			require.LessOrEqual(t, d, max)
			require.Less(t, d, exp+base+1)
		}
	}
}

// --- sender ---

type received struct {
	header http.Header
	body   []byte
}

type receiver struct {
	mu     sync.Mutex
	got    []received
	status atomic.Int32
}

func newReceiver(t *testing.T, status int) (*receiver, *httptest.Server) {
	rc := &receiver{}
	rc.status.Store(int32(status))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		rc.mu.Lock()
		rc.got = append(rc.got, received{header: r.Header.Clone(), body: b})
		rc.mu.Unlock()
		w.WriteHeader(int(rc.status.Load()))
		_, _ = w.Write([]byte("receiver says hi"))
	}))
	t.Cleanup(srv.Close)
	return rc, srv
}

func (rc *receiver) all() []received {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	return append([]received(nil), rc.got...)
}

func payloadFor(id, eventType string) []byte {
	b, _ := json.Marshal(domain.EventPayload{EventID: id, EventType: eventType, Instance: domain.EventInstance{InstanceID: "inst_1"}})
	return b
}

func TestWebhookSenderHeadersAndBody(t *testing.T) {
	rc, srv := newReceiver(t, http.StatusNoContent)
	s := &WebhookSender{URL: srv.URL, Secret: testSecret}
	payload := payloadFor("msg_1", domain.EventInstanceCreated)
	err := s.Send(context.Background(), domain.OutboxMessage{MessageID: "msg_1", EventType: domain.EventInstanceCreated, Payload: payload})
	require.NoError(t, err)
	got := rc.all()
	require.Len(t, got, 1)
	h := got[0].header
	require.Equal(t, payload, got[0].body)
	require.Equal(t, "application/json", h.Get("Content-Type"))
	require.Equal(t, "workflow-engine-relay/1", h.Get("User-Agent"))
	require.Equal(t, "msg_1", h.Get("X-Event-ID"))
	require.Equal(t, domain.EventInstanceCreated, h.Get("X-Event-Type"))
	require.True(t, Verify(testSecret, got[0].body, h.Get("X-Signature-256")))
}

func TestWebhookSenderNon2xx(t *testing.T) {
	for _, code := range []int{400, 404, 500, 503} {
		_, srv := newReceiver(t, code)
		s := &WebhookSender{URL: srv.URL, Secret: testSecret, Client: srv.Client()}
		err := s.Send(context.Background(), domain.OutboxMessage{MessageID: "m", Payload: []byte("{}")})
		require.Error(t, err)
		require.Contains(t, err.Error(), fmt.Sprintf("HTTP %d", code))
		require.Contains(t, err.Error(), "receiver says hi")
	}
}

func TestWebhookSenderErrorBodyTruncated(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(500)
		_, _ = w.Write([]byte(strings.Repeat("x", 100<<10)))
	}))
	defer srv.Close()
	err := (&WebhookSender{URL: srv.URL, Secret: testSecret}).Send(context.Background(), domain.OutboxMessage{Payload: []byte("{}")})
	require.Error(t, err)
	require.LessOrEqual(t, len(err.Error()), 4<<10+64)
}

func TestWebhookSenderTransportError(t *testing.T) {
	err := (&WebhookSender{URL: "http://127.0.0.1:1", Secret: testSecret}).Send(context.Background(), domain.OutboxMessage{Payload: []byte("{}")})
	require.Error(t, err)
}

// --- relay ---

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time      { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *fakeClock) Add(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

var t0 = time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

func newMsg(id string, attempts, maxAttempts int) domain.OutboxMessage {
	return domain.OutboxMessage{
		MessageID: id, InstanceID: "inst_1", EventType: domain.EventTransitionCompleted,
		Payload: payloadFor(id, domain.EventTransitionCompleted), Status: domain.OutboxPending,
		Attempts: attempts, MaxAttempts: maxAttempts, NextRetryAt: t0, CreatedAt: t0, UpdatedAt: t0,
	}
}

func relayCfg() Config {
	return Config{PollInterval: 10 * time.Millisecond, LeaseDuration: 30 * time.Second, BatchSize: 10,
		Concurrency: 3, BackoffBase: time.Second, BackoffMax: time.Minute, SendTimeout: 2 * time.Second}
}

func TestRelaySuccessMarksSentWithSignedHeaders(t *testing.T) {
	rc, srv := newReceiver(t, 200)
	store := newFakeStore(newMsg("msg_a", 0, 8), newMsg("msg_b", 0, 8))
	clk := &fakeClock{t: t0}
	r := NewRelay(store, &WebhookSender{URL: srv.URL, Secret: testSecret}, relayCfg(), clk.Now, discardLogger())

	n, err := r.ProcessOnce(context.Background())
	require.NoError(t, err)
	require.Equal(t, 2, n)
	for _, id := range []string{"msg_a", "msg_b"} {
		m := store.get(id)
		require.Equal(t, domain.OutboxSent, m.Status)
		require.Equal(t, 1, m.Attempts)
		require.Nil(t, m.LockedUntil)
	}
	got := rc.all()
	require.Len(t, got, 2)
	seen := map[string]bool{}
	for _, g := range got {
		require.True(t, Verify(testSecret, g.body, g.header.Get("X-Signature-256")))
		var p domain.EventPayload
		require.NoError(t, json.Unmarshal(g.body, &p))
		require.Equal(t, p.EventID, g.header.Get("X-Event-ID"))
		require.Equal(t, domain.EventTransitionCompleted, g.header.Get("X-Event-Type"))
		seen[g.header.Get("X-Event-ID")] = true
	}
	require.Equal(t, map[string]bool{"msg_a": true, "msg_b": true}, seen)

	n, err = r.ProcessOnce(context.Background())
	require.NoError(t, err)
	require.Zero(t, n)
}

func TestRelayFailureSchedulesRetry(t *testing.T) {
	_, srv := newReceiver(t, 500)
	store := newFakeStore(newMsg("msg_a", 0, 8))
	clk := &fakeClock{t: t0}
	r := NewRelay(store, &WebhookSender{URL: srv.URL, Secret: testSecret}, relayCfg(), clk.Now, discardLogger())

	_, err := r.ProcessOnce(context.Background())
	require.NoError(t, err)
	m := store.get("msg_a")
	require.Equal(t, domain.OutboxPending, m.Status)
	require.Equal(t, 1, m.Attempts)
	require.True(t, m.NextRetryAt.After(t0))
	require.False(t, m.NextRetryAt.After(t0.Add(2*time.Second))) // base 1s + jitter < 1s
	require.Contains(t, m.LastError, "HTTP 500")

	// Not due yet.
	n, err := r.ProcessOnce(context.Background())
	require.NoError(t, err)
	require.Zero(t, n)

	// Due after the backoff.
	clk.Add(2 * time.Second)
	n, err = r.ProcessOnce(context.Background())
	require.NoError(t, err)
	require.Equal(t, 1, n)
	m = store.get("msg_a")
	require.Equal(t, 2, m.Attempts)
	require.Equal(t, domain.OutboxPending, m.Status)
	require.True(t, m.NextRetryAt.After(clk.Now().Add(2*time.Second-time.Millisecond))) // 2^1 * base
}

func TestRelayFailsAfterMaxAttempts(t *testing.T) {
	rc, srv := newReceiver(t, 400) // 4xx is retried too (A17)
	store := newFakeStore(newMsg("msg_a", 0, 3))
	clk := &fakeClock{t: t0}
	r := NewRelay(store, &WebhookSender{URL: srv.URL, Secret: testSecret}, relayCfg(), clk.Now, discardLogger())

	for i := 0; i < 3; i++ {
		n, err := r.ProcessOnce(context.Background())
		require.NoError(t, err)
		require.Equal(t, 1, n, "round %d", i)
		clk.Add(10 * time.Minute)
	}
	m := store.get("msg_a")
	require.Equal(t, domain.OutboxFailed, m.Status)
	require.Equal(t, 3, m.Attempts)
	require.Contains(t, m.LastError, "HTTP 400")
	require.Len(t, rc.all(), 3)

	n, err := r.ProcessOnce(context.Background())
	require.NoError(t, err)
	require.Zero(t, n)
}

func TestRelayRecoversAfterTransientFailure(t *testing.T) {
	rc, srv := newReceiver(t, 503)
	store := newFakeStore(newMsg("msg_a", 0, 8))
	clk := &fakeClock{t: t0}
	r := NewRelay(store, &WebhookSender{URL: srv.URL, Secret: testSecret}, relayCfg(), clk.Now, discardLogger())
	_, err := r.ProcessOnce(context.Background())
	require.NoError(t, err)
	rc.status.Store(200)
	clk.Add(time.Minute)
	_, err = r.ProcessOnce(context.Background())
	require.NoError(t, err)
	m := store.get("msg_a")
	require.Equal(t, domain.OutboxSent, m.Status)
	require.Equal(t, 2, m.Attempts)
	got := rc.all()
	require.Len(t, got, 2)
	require.Equal(t, got[0].header.Get("X-Event-ID"), got[1].header.Get("X-Event-ID"))
}

func TestRelayLeaseExpiryRedelivers(t *testing.T) {
	store := newFakeStore(newMsg("msg_a", 0, 8))
	clk := &fakeClock{t: t0}
	cfg := relayCfg()

	// A crashed relay claimed the message and never marked it.
	claimed, err := store.ClaimPending(context.Background(), 10, cfg.LeaseDuration, clk.Now())
	require.NoError(t, err)
	require.Len(t, claimed, 1)

	rc, srv := newReceiver(t, 200)
	r := NewRelay(store, &WebhookSender{URL: srv.URL, Secret: testSecret}, cfg, clk.Now, discardLogger())
	n, err := r.ProcessOnce(context.Background())
	require.NoError(t, err)
	require.Zero(t, n, "still leased")

	clk.Add(cfg.LeaseDuration)
	n, err = r.ProcessOnce(context.Background())
	require.NoError(t, err)
	require.Equal(t, 1, n)
	require.Equal(t, domain.OutboxSent, store.get("msg_a").Status)
	require.Len(t, rc.all(), 1)
}

// lostLeaseStore makes every Mark* report the lease as lost.
type lostLeaseStore struct{ *fakeStore }

func (s lostLeaseStore) MarkSent(ctx context.Context, id string, now time.Time) error {
	_ = s.fakeStore.mark(id, now, func(m *domain.OutboxMessage) { m.Status = domain.OutboxPending })
	return s.fakeStore.MarkSent(ctx, id, now) // ErrNotFound: status is no longer PROCESSING
}

func TestRelayIgnoresLostLease(t *testing.T) {
	_, srv := newReceiver(t, 200)
	store := lostLeaseStore{newFakeStore(newMsg("msg_a", 0, 8))}
	r := NewRelay(store, &WebhookSender{URL: srv.URL, Secret: testSecret}, relayCfg(), (&fakeClock{t: t0}).Now, discardLogger())
	n, err := r.ProcessOnce(context.Background())
	require.NoError(t, err)
	require.Equal(t, 1, n)
}

type countingSender struct {
	inflight, peak atomic.Int32
	calls          atomic.Int32
	delay          time.Duration
	err            error
}

func (s *countingSender) Send(ctx context.Context, _ domain.OutboxMessage) error {
	s.calls.Add(1)
	cur := s.inflight.Add(1)
	defer s.inflight.Add(-1)
	for {
		p := s.peak.Load()
		if cur <= p || s.peak.CompareAndSwap(p, cur) {
			break
		}
	}
	select {
	case <-time.After(s.delay):
		return s.err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestRelayBoundedConcurrency(t *testing.T) {
	var msgs []domain.OutboxMessage
	for i := 0; i < 10; i++ {
		msgs = append(msgs, newMsg(fmt.Sprintf("msg_%02d", i), 0, 8))
	}
	store := newFakeStore(msgs...)
	s := &countingSender{delay: 20 * time.Millisecond}
	r := NewRelay(store, s, relayCfg(), (&fakeClock{t: t0}).Now, discardLogger())
	n, err := r.ProcessOnce(context.Background())
	require.NoError(t, err)
	require.Equal(t, 10, n)
	require.Equal(t, int32(10), s.calls.Load())
	require.LessOrEqual(t, s.peak.Load(), int32(3))
	require.GreaterOrEqual(t, s.peak.Load(), int32(2))
}

func TestRelayPerMessageTimeout(t *testing.T) {
	store := newFakeStore(newMsg("msg_a", 0, 8))
	cfg := relayCfg()
	cfg.SendTimeout = 20 * time.Millisecond
	r := NewRelay(store, &countingSender{delay: time.Hour}, cfg, (&fakeClock{t: t0}).Now, discardLogger())
	start := time.Now()
	_, err := r.ProcessOnce(context.Background())
	require.NoError(t, err)
	require.Less(t, time.Since(start), 5*time.Second)
	m := store.get("msg_a")
	require.Equal(t, domain.OutboxPending, m.Status)
	require.Contains(t, m.LastError, "deadline")
}

type errClaimStore struct{ *fakeStore }

func (errClaimStore) ClaimPending(context.Context, int, time.Duration, time.Time) ([]domain.OutboxMessage, error) {
	return nil, errors.New("db down")
}

func TestRelayClaimError(t *testing.T) {
	r := NewRelay(errClaimStore{newFakeStore()}, &countingSender{}, relayCfg(), nil, discardLogger())
	_, err := r.ProcessOnce(context.Background())
	require.ErrorContains(t, err, "db down")
}

func TestRelayRunDrainsAndStops(t *testing.T) {
	var msgs []domain.OutboxMessage
	for i := 0; i < 25; i++ { // more than one batch: exercises the immediate re-poll
		msgs = append(msgs, newMsg(fmt.Sprintf("msg_%02d", i), 0, 8))
	}
	store := newFakeStore(msgs...)
	rc, srv := newReceiver(t, 200)
	cfg := relayCfg()
	cfg.PollInterval = time.Hour // only the full-batch fast path can drain everything
	r := NewRelay(store, &WebhookSender{URL: srv.URL, Secret: testSecret}, cfg, (&fakeClock{t: t0}).Now, discardLogger())

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- r.Run(ctx) }()
	require.Eventually(t, func() bool { return len(rc.all()) == 25 }, 5*time.Second, 5*time.Millisecond)
	cancel()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not stop")
	}
	for i := 0; i < 25; i++ {
		require.Equal(t, domain.OutboxSent, store.get(fmt.Sprintf("msg_%02d", i)).Status)
	}
}

func TestRelayShutdownDoesNotCountAbortedAttempt(t *testing.T) {
	store := newFakeStore(newMsg("msg_a", 0, 8))
	s := &countingSender{delay: time.Hour}
	r := NewRelay(store, s, relayCfg(), (&fakeClock{t: t0}).Now, discardLogger())
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- r.Run(ctx) }()
	require.Eventually(t, func() bool { return s.inflight.Load() == 1 }, 5*time.Second, time.Millisecond)
	cancel()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not stop")
	}
	m := store.get("msg_a")
	require.Equal(t, domain.OutboxProcessing, m.Status)
	require.Equal(t, 0, m.Attempts)
}
