package mongodb

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/faizulg/workflow-engine/internal/domain"
	"github.com/faizulg/workflow-engine/internal/ports"
)

// claimFilter matches due PENDING messages and PROCESSING messages whose lease expired.
// A null locked_until never matches {$lte: now}.
func claimFilter(now time.Time) bson.D {
	return bson.D{{Key: "$or", Value: bson.A{
		bson.D{
			{Key: "status", Value: string(domain.OutboxPending)},
			{Key: "next_retry_at", Value: bson.D{{Key: "$lte", Value: now}}},
		},
		bson.D{
			{Key: "status", Value: string(domain.OutboxProcessing)},
			{Key: "locked_until", Value: bson.D{{Key: "$lte", Value: now}}},
		},
	}}}
}

// ClaimPending claims up to batchSize messages, one atomic FindOneAndUpdate per
// message (outside any transaction). Each FindOneAndUpdate atomically flips the
// matched document out of the filter (status=PROCESSING, locked_until=now+lease > now),
// so concurrent claimers never receive the same message within one lease.
// The result is ordered by (next_retry_at, message_id). On error, nothing is
// returned; messages already claimed in this call become claimable again when
// their lease expires.
func (s *Store) ClaimPending(ctx context.Context, batchSize int, leaseDuration time.Duration, now time.Time) ([]domain.OutboxMessage, error) {
	out := []domain.OutboxMessage{}
	if batchSize <= 0 {
		return out, nil
	}
	now = now.UTC()
	lockedUntil := now.Add(leaseDuration)
	filter := claimFilter(now)
	update := bson.D{{Key: "$set", Value: bson.D{
		{Key: "status", Value: string(domain.OutboxProcessing)},
		{Key: "locked_until", Value: lockedUntil},
		{Key: "updated_at", Value: now},
	}}}
	opts := options.FindOneAndUpdate().
		SetSort(bson.D{{Key: "next_retry_at", Value: 1}, {Key: "_id", Value: 1}}).
		SetReturnDocument(options.After)

	for len(out) < batchSize {
		var doc outboxDoc
		err := s.outbox.FindOneAndUpdate(ctx, filter, update, opts).Decode(&doc)
		if errors.Is(err, mongo.ErrNoDocuments) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("mongodb: claim pending: %w", err)
		}
		out = append(out, fromOutboxDoc(doc))
	}
	// Already in order (each call takes the smallest remaining key); sort defensively.
	slices.SortStableFunc(out, func(a, b domain.OutboxMessage) int {
		if c := a.NextRetryAt.Compare(b.NextRetryAt); c != 0 {
			return c
		}
		return strings.Compare(a.MessageID, b.MessageID)
	})
	return out, nil
}

// markProcessing applies set (+ attempts+1, locked_until=null) only when the message
// is PROCESSING; otherwise (or if missing) it returns ErrNotFound.
func (s *Store) markProcessing(ctx context.Context, op, messageID string, set bson.D) error {
	set = append(set, bson.E{Key: "locked_until", Value: nil})
	res, err := s.outbox.UpdateOne(ctx,
		bson.D{{Key: "_id", Value: messageID}, {Key: "status", Value: string(domain.OutboxProcessing)}},
		bson.D{
			{Key: "$set", Value: set},
			{Key: "$inc", Value: bson.D{{Key: "attempts", Value: 1}}},
		},
	)
	if err != nil {
		return fmt.Errorf("mongodb: %s: %w", op, err)
	}
	if res.MatchedCount == 0 {
		return fmt.Errorf("mongodb: %s: message %s not PROCESSING: %w", op, messageID, ports.ErrNotFound)
	}
	return nil
}

func (s *Store) MarkSent(ctx context.Context, messageID string, now time.Time) error {
	return s.markProcessing(ctx, "mark sent", messageID, bson.D{
		{Key: "status", Value: string(domain.OutboxSent)},
		{Key: "updated_at", Value: now.UTC()},
	})
}

func (s *Store) MarkRetry(ctx context.Context, messageID string, nextRetryAt time.Time, lastErr string, now time.Time) error {
	return s.markProcessing(ctx, "mark retry", messageID, bson.D{
		{Key: "status", Value: string(domain.OutboxPending)},
		{Key: "next_retry_at", Value: nextRetryAt.UTC()},
		{Key: "last_error", Value: lastErr},
		{Key: "updated_at", Value: now.UTC()},
	})
}

func (s *Store) MarkFailed(ctx context.Context, messageID string, lastErr string, now time.Time) error {
	return s.markProcessing(ctx, "mark failed", messageID, bson.D{
		{Key: "status", Value: string(domain.OutboxFailed)},
		{Key: "last_error", Value: lastErr},
		{Key: "updated_at", Value: now.UTC()},
	})
}

func (s *Store) GetOutboxMessage(ctx context.Context, messageID string) (domain.OutboxMessage, error) {
	var doc outboxDoc
	if err := s.outbox.FindOne(ctx, bson.D{{Key: "_id", Value: messageID}}).Decode(&doc); err != nil {
		return domain.OutboxMessage{}, mapFindError("get outbox message", err)
	}
	return fromOutboxDoc(doc), nil
}
