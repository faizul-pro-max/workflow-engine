package outbox

import (
	"context"
	"sort"
	"sync"
	"time"

	"github.com/faizulg/workflow-engine/internal/domain"
	"github.com/faizulg/workflow-engine/internal/ports"
)

// fakeStore is an in-memory ports.OutboxStore implementing the frozen contract
// (claim of due PENDING or lease-expired PROCESSING rows; Mark* only on PROCESSING).
type fakeStore struct {
	mu   sync.Mutex
	msgs map[string]*domain.OutboxMessage
}

var _ ports.OutboxStore = (*fakeStore)(nil)

func newFakeStore(msgs ...domain.OutboxMessage) *fakeStore {
	s := &fakeStore{msgs: map[string]*domain.OutboxMessage{}}
	for i := range msgs {
		m := msgs[i]
		s.msgs[m.MessageID] = &m
	}
	return s
}

func (s *fakeStore) get(id string) domain.OutboxMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := *s.msgs[id]
	return m
}

func (s *fakeStore) ClaimPending(_ context.Context, batchSize int, lease time.Duration, now time.Time) ([]domain.OutboxMessage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var due []*domain.OutboxMessage
	for _, m := range s.msgs {
		pending := m.Status == domain.OutboxPending && !m.NextRetryAt.After(now)
		expired := m.Status == domain.OutboxProcessing && m.LockedUntil != nil && !m.LockedUntil.After(now)
		if pending || expired {
			due = append(due, m)
		}
	}
	sort.Slice(due, func(i, j int) bool { return due[i].NextRetryAt.Before(due[j].NextRetryAt) })
	if len(due) > batchSize {
		due = due[:batchSize]
	}
	out := make([]domain.OutboxMessage, 0, len(due))
	for _, m := range due {
		lu := now.Add(lease)
		m.Status = domain.OutboxProcessing
		m.LockedUntil = &lu
		m.UpdatedAt = now
		out = append(out, *m)
	}
	return out, nil
}

func (s *fakeStore) mark(id string, now time.Time, f func(m *domain.OutboxMessage)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, ok := s.msgs[id]
	if !ok || m.Status != domain.OutboxProcessing {
		return ports.ErrNotFound
	}
	m.Attempts++
	m.LockedUntil = nil
	m.UpdatedAt = now
	f(m)
	return nil
}

func (s *fakeStore) MarkSent(_ context.Context, id string, now time.Time) error {
	return s.mark(id, now, func(m *domain.OutboxMessage) { m.Status = domain.OutboxSent })
}

func (s *fakeStore) MarkRetry(_ context.Context, id string, next time.Time, lastErr string, now time.Time) error {
	return s.mark(id, now, func(m *domain.OutboxMessage) {
		m.Status = domain.OutboxPending
		m.NextRetryAt = next
		m.LastError = lastErr
	})
}

func (s *fakeStore) MarkFailed(_ context.Context, id string, lastErr string, now time.Time) error {
	return s.mark(id, now, func(m *domain.OutboxMessage) {
		m.Status = domain.OutboxFailed
		m.LastError = lastErr
	})
}
