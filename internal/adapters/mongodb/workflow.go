package mongodb

import (
	"context"
	"errors"
	"fmt"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/faizulg/workflow-engine/internal/domain"
	"github.com/faizulg/workflow-engine/internal/ports"
)

// ---- definitions ----

func (s *Store) CreateDefinition(ctx context.Context, def domain.WorkflowDefinition) error {
	_, err := s.definitions.InsertOne(ctx, toDefinitionDoc(def))
	return mapWriteError("create definition", err)
}

func (s *Store) GetDefinition(ctx context.Context, workflowID string, version int) (domain.WorkflowDefinition, error) {
	var doc definitionDoc
	err := s.definitions.FindOne(ctx, bson.D{{Key: "workflow_id", Value: workflowID}, {Key: "version", Value: version}}).Decode(&doc)
	if err != nil {
		return domain.WorkflowDefinition{}, mapFindError("get definition", err)
	}
	return fromDefinitionDoc(doc), nil
}

func (s *Store) GetLatestDefinition(ctx context.Context, workflowID string) (domain.WorkflowDefinition, error) {
	var doc definitionDoc
	err := s.definitions.FindOne(ctx,
		bson.D{{Key: "workflow_id", Value: workflowID}},
		options.FindOne().SetSort(bson.D{{Key: "version", Value: -1}}),
	).Decode(&doc)
	if err != nil {
		return domain.WorkflowDefinition{}, mapFindError("get latest definition", err)
	}
	return fromDefinitionDoc(doc), nil
}

// ---- instances ----

// CreateInstance atomically checks that the definition exists and inserts the
// instance, its audit entry and outbox messages. inst.Votes is ignored (a new
// instance has no votes).
func (s *Store) CreateInstance(ctx context.Context, inst domain.WorkflowInstance, audit domain.AuditEntry, outbox []domain.OutboxMessage) error {
	return s.inTxn(ctx, "create instance", func(sctx context.Context) error {
		var probe struct {
			ID string `bson:"_id"`
		}
		err := s.definitions.FindOne(sctx,
			bson.D{{Key: "workflow_id", Value: inst.WorkflowID}, {Key: "version", Value: inst.WorkflowVersion}},
			options.FindOne().SetProjection(bson.D{{Key: "_id", Value: 1}}),
		).Decode(&probe)
		if err != nil {
			if errors.Is(err, mongo.ErrNoDocuments) {
				return fmt.Errorf("mongodb: create instance: definition %s v%d: %w", inst.WorkflowID, inst.WorkflowVersion, ports.ErrNotFound)
			}
			return err
		}
		if _, err := s.instances.InsertOne(sctx, toInstanceDoc(inst)); err != nil {
			return err
		}
		if _, err := s.audit.InsertOne(sctx, toAuditDoc(audit)); err != nil {
			return err
		}
		if len(outbox) > 0 {
			if _, err := s.outbox.InsertMany(sctx, toOutboxDocs(outbox)); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) GetInstance(ctx context.Context, instanceID string) (domain.WorkflowInstance, error) {
	var out domain.WorkflowInstance
	err := s.readTxn(ctx, "get instance", func(sctx context.Context) error {
		var doc instanceDoc
		if err := s.instances.FindOne(sctx, bson.D{{Key: "_id", Value: instanceID}}).Decode(&doc); err != nil {
			return mapFindError("get instance", err)
		}
		votes, err := s.findVotes(sctx, instanceID)
		if err != nil {
			return err
		}
		out = fromInstanceDoc(doc, votes)
		return nil
	})
	return out, err
}

func (s *Store) ListInstancesByEntity(ctx context.Context, entityType, entityID string) ([]domain.WorkflowInstance, error) {
	out := []domain.WorkflowInstance{}
	err := s.readTxn(ctx, "list instances", func(sctx context.Context) error {
		cur, err := s.instances.Find(sctx,
			bson.D{{Key: "entity_type", Value: entityType}, {Key: "entity_id", Value: entityID}},
			options.Find().SetSort(bson.D{{Key: "created_at", Value: 1}, {Key: "_id", Value: 1}}),
		)
		if err != nil {
			return err
		}
		var docs []instanceDoc
		if err := cur.All(sctx, &docs); err != nil {
			return err
		}
		if len(docs) == 0 {
			return nil
		}
		ids := make([]string, len(docs))
		for i, d := range docs {
			ids[i] = d.ID
		}
		byInstance, err := s.findVotesFor(sctx, ids)
		if err != nil {
			return err
		}
		out = make([]domain.WorkflowInstance, len(docs))
		for i, d := range docs {
			out[i] = fromInstanceDoc(d, byInstance[d.ID])
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Store) GetAuditTrail(ctx context.Context, instanceID string) ([]domain.AuditEntry, error) {
	cur, err := s.audit.Find(ctx,
		bson.D{{Key: "instance_id", Value: instanceID}},
		options.Find().SetSort(bson.D{{Key: "occurred_at", Value: 1}, {Key: "_id", Value: 1}}),
	)
	if err != nil {
		return nil, fmt.Errorf("mongodb: get audit trail: %w", err)
	}
	var docs []auditDoc
	if err := cur.All(ctx, &docs); err != nil {
		return nil, fmt.Errorf("mongodb: get audit trail: %w", err)
	}
	out := make([]domain.AuditEntry, len(docs))
	for i, d := range docs {
		out[i] = fromAuditDoc(d)
	}
	return out, nil
}

// CommitTransition: in one transaction, version-filtered FindOneAndUpdate of the
// mutable fields (+$inc version), insert vote / audit / outbox, then read back all
// votes so the result equals a subsequent GetInstance.
func (s *Store) CommitTransition(ctx context.Context, cmd ports.TransitionCommit) (domain.WorkflowInstance, error) {
	instanceID := cmd.Instance.InstanceID
	var out domain.WorkflowInstance
	err := s.inTxn(ctx, "commit transition", func(sctx context.Context) error {
		update := bson.D{
			{Key: "$set", Value: bson.D{
				{Key: "current_state", Value: cmd.Instance.CurrentState},
				{Key: "status", Value: string(cmd.Instance.Status)},
				{Key: "state_seq", Value: cmd.Instance.StateSeq},
				{Key: "entity_context", Value: cmd.Instance.EntityContext},
				{Key: "updated_at", Value: cmd.Instance.UpdatedAt.UTC()},
			}},
			{Key: "$inc", Value: bson.D{{Key: "version", Value: int64(1)}}},
		}
		var doc instanceDoc
		err := s.instances.FindOneAndUpdate(sctx,
			bson.D{{Key: "_id", Value: instanceID}, {Key: "version", Value: cmd.ExpectedVersion}},
			update,
			options.FindOneAndUpdate().SetReturnDocument(options.After),
		).Decode(&doc)
		if errors.Is(err, mongo.ErrNoDocuments) {
			n, cerr := s.instances.CountDocuments(sctx, bson.D{{Key: "_id", Value: instanceID}})
			if cerr != nil {
				return cerr
			}
			if n == 0 {
				return fmt.Errorf("mongodb: commit transition: instance %s: %w", instanceID, ports.ErrNotFound)
			}
			return fmt.Errorf("mongodb: commit transition: instance %s expected version %d: %w",
				instanceID, cmd.ExpectedVersion, ports.ErrVersionConflict)
		}
		if err != nil {
			return err
		}

		if cmd.AppendedVote != nil {
			if _, err := s.votes.InsertOne(sctx, toVoteDoc(*cmd.AppendedVote)); err != nil {
				return mapVoteInsertError(err)
			}
		}
		if _, err := s.audit.InsertOne(sctx, toAuditDoc(cmd.Audit)); err != nil {
			return err
		}
		if len(cmd.Outbox) > 0 {
			if _, err := s.outbox.InsertMany(sctx, toOutboxDocs(cmd.Outbox)); err != nil {
				return err
			}
		}
		votes, err := s.findVotes(sctx, instanceID)
		if err != nil {
			return err
		}
		out = fromInstanceDoc(doc, votes)
		return nil
	})
	if err != nil {
		return domain.WorkflowInstance{}, err
	}
	return out, nil
}

// findVotes returns all votes of an instance ordered by (voted_at, vote_id); nil when none.
func (s *Store) findVotes(ctx context.Context, instanceID string) ([]domain.ApprovalVote, error) {
	m, err := s.findVotesFor(ctx, []string{instanceID})
	if err != nil {
		return nil, err
	}
	return m[instanceID], nil
}

func (s *Store) findVotesFor(ctx context.Context, instanceIDs []string) (map[string][]domain.ApprovalVote, error) {
	cur, err := s.votes.Find(ctx,
		bson.D{{Key: "instance_id", Value: bson.D{{Key: "$in", Value: instanceIDs}}}},
		options.Find().SetSort(bson.D{{Key: "voted_at", Value: 1}, {Key: "_id", Value: 1}}),
	)
	if err != nil {
		return nil, fmt.Errorf("mongodb: find votes: %w", err)
	}
	var docs []voteDoc
	if err := cur.All(ctx, &docs); err != nil {
		return nil, fmt.Errorf("mongodb: find votes: %w", err)
	}
	out := make(map[string][]domain.ApprovalVote, len(instanceIDs))
	for _, d := range docs {
		out[d.InstanceID] = append(out[d.InstanceID], fromVoteDoc(d))
	}
	return out, nil
}

// readTxn runs read-only fn inside a transaction so that multi-collection reads
// (instance + votes) come from one storage snapshot and are mutually consistent.
// Read concern "local" is used (rather than "snapshot", which reads at the
// majority-commit point) so the latest acknowledged writes are always visible.
// Errors are wrapped but not translated to ErrVersionConflict (reads do not conflict).
func (s *Store) readTxn(ctx context.Context, op string, fn func(sctx context.Context) error) error {
	sess, err := s.client.StartSession()
	if err != nil {
		return fmt.Errorf("mongodb: %s: start session: %w", op, err)
	}
	defer sess.EndSession(context.WithoutCancel(ctx))
	if err := sess.StartTransaction(readTxnOptions()); err != nil {
		return fmt.Errorf("mongodb: %s: start transaction: %w", op, err)
	}
	sctx := mongo.NewSessionContext(ctx, sess)
	if err := fn(sctx); err != nil {
		_ = sess.AbortTransaction(context.WithoutCancel(ctx))
		if isPortsError(err) {
			return err
		}
		return fmt.Errorf("mongodb: %s: %w", op, err)
	}
	if err := sess.CommitTransaction(sctx); err != nil {
		return fmt.Errorf("mongodb: %s: commit: %w", op, err)
	}
	return nil
}
