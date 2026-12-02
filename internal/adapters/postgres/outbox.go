package postgres

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/faizulg/workflow-engine/internal/domain"
	"github.com/faizulg/workflow-engine/internal/ports"
)

const outboxCols = `message_id, instance_id, event_type, payload, status, attempts, max_attempts,
	next_retry_at, locked_until, last_error, created_at, updated_at`

// insertOutbox inserts all messages with a single batch round trip.
func insertOutbox(ctx context.Context, tx pgx.Tx, msgs []domain.OutboxMessage) error {
	if len(msgs) == 0 {
		return nil
	}
	b := &pgx.Batch{}
	for _, m := range msgs {
		payload := string(m.Payload)
		if len(m.Payload) == 0 {
			payload = "null"
		}
		b.Queue(`
			INSERT INTO outbox_events (`+outboxCols+`)
			VALUES ($1, $2, $3, $4::jsonb, $5, $6, $7, $8, $9, $10, $11, $12)`,
			m.MessageID, m.InstanceID, m.EventType, payload, string(m.Status), m.Attempts, m.MaxAttempts,
			m.NextRetryAt, m.LockedUntil, m.LastError, m.CreatedAt, m.UpdatedAt)
	}
	if err := tx.SendBatch(ctx, b).Close(); err != nil {
		return mapWriteErr("insert outbox", err, nil)
	}
	return nil
}

// ClaimPending claims up to batchSize due (or lease-expired) messages with
// FOR UPDATE SKIP LOCKED, so concurrent claimers never receive the same message
// within one lease. Result is ordered by (next_retry_at, message_id).
func (s *Store) ClaimPending(ctx context.Context, batchSize int, leaseDuration time.Duration, now time.Time) ([]domain.OutboxMessage, error) {
	if batchSize <= 0 {
		return []domain.OutboxMessage{}, nil
	}
	rows, err := s.pool.Query(ctx, `
		WITH due AS (
			SELECT message_id FROM outbox_events
			WHERE (status = 'PENDING' AND next_retry_at <= $1)
			   OR (status = 'PROCESSING' AND locked_until <= $1)
			ORDER BY next_retry_at, message_id COLLATE "C"
			LIMIT $2
			FOR UPDATE SKIP LOCKED
		)
		UPDATE outbox_events o
		SET status = 'PROCESSING', locked_until = $3, updated_at = $1
		FROM due
		WHERE o.message_id = due.message_id
		RETURNING o.message_id, o.instance_id, o.event_type, o.payload, o.status, o.attempts, o.max_attempts,
		          o.next_retry_at, o.locked_until, o.last_error, o.created_at, o.updated_at`,
		now, int64(batchSize), now.Add(leaseDuration))
	if err != nil {
		return nil, fmt.Errorf("postgres: claim pending: %w", err)
	}
	defer rows.Close()
	out := []domain.OutboxMessage{}
	for rows.Next() {
		m, err := scanOutbox(rows)
		if err != nil {
			return nil, fmt.Errorf("postgres: claim pending: scan: %w", err)
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("postgres: claim pending: %w", err)
	}
	// UPDATE ... RETURNING does not preserve the CTE's order.
	sort.Slice(out, func(i, j int) bool {
		if !out[i].NextRetryAt.Equal(out[j].NextRetryAt) {
			return out[i].NextRetryAt.Before(out[j].NextRetryAt)
		}
		return out[i].MessageID < out[j].MessageID
	})
	return out, nil
}

// MarkSent -> SENT. ErrNotFound unless the message is PROCESSING.
func (s *Store) MarkSent(ctx context.Context, messageID string, now time.Time) error {
	return s.mark(ctx, "mark sent", `
		UPDATE outbox_events
		SET status = 'SENT', attempts = attempts + 1, locked_until = NULL, updated_at = $2
		WHERE message_id = $1 AND status = 'PROCESSING'`, messageID, now)
}

// MarkRetry -> PENDING with a new next_retry_at. ErrNotFound unless PROCESSING.
func (s *Store) MarkRetry(ctx context.Context, messageID string, nextRetryAt time.Time, lastErr string, now time.Time) error {
	return s.mark(ctx, "mark retry", `
		UPDATE outbox_events
		SET status = 'PENDING', attempts = attempts + 1, locked_until = NULL,
		    next_retry_at = $2, last_error = $3, updated_at = $4
		WHERE message_id = $1 AND status = 'PROCESSING'`, messageID, nextRetryAt, lastErr, now)
}

// MarkFailed -> FAILED. ErrNotFound unless PROCESSING.
func (s *Store) MarkFailed(ctx context.Context, messageID string, lastErr string, now time.Time) error {
	return s.mark(ctx, "mark failed", `
		UPDATE outbox_events
		SET status = 'FAILED', attempts = attempts + 1, locked_until = NULL,
		    last_error = $2, updated_at = $3
		WHERE message_id = $1 AND status = 'PROCESSING'`, messageID, lastErr, now)
}

func (s *Store) mark(ctx context.Context, op, sql string, args ...any) error {
	tag, err := s.pool.Exec(ctx, sql, args...)
	if err != nil {
		return fmt.Errorf("postgres: %s: %w", op, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("postgres: %s: %w", op, ports.ErrNotFound)
	}
	return nil
}

// GetOutboxMessage returns ErrNotFound if missing.
func (s *Store) GetOutboxMessage(ctx context.Context, messageID string) (domain.OutboxMessage, error) {
	m, err := scanOutbox(s.pool.QueryRow(ctx, `SELECT `+outboxCols+` FROM outbox_events WHERE message_id = $1`, messageID))
	if err != nil {
		return domain.OutboxMessage{}, mapReadErr("get outbox message", err)
	}
	return m, nil
}

func scanOutbox(row interface{ Scan(...any) error }) (domain.OutboxMessage, error) {
	var (
		m           domain.OutboxMessage
		status      string
		attempts    int32
		maxAttempts int32
		lockedUntil *time.Time
	)
	if err := row.Scan(&m.MessageID, &m.InstanceID, &m.EventType, &m.Payload, &status, &attempts, &maxAttempts,
		&m.NextRetryAt, &lockedUntil, &m.LastError, &m.CreatedAt, &m.UpdatedAt); err != nil {
		return domain.OutboxMessage{}, err
	}
	m.Status = domain.OutboxStatus(status)
	m.Attempts = int(attempts)
	m.MaxAttempts = int(maxAttempts)
	m.NextRetryAt = m.NextRetryAt.UTC()
	m.CreatedAt = m.CreatedAt.UTC()
	m.UpdatedAt = m.UpdatedAt.UTC()
	if lockedUntil != nil {
		t := lockedUntil.UTC()
		m.LockedUntil = &t
	}
	return m, nil
}
