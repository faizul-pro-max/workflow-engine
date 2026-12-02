// Package mongodb implements ports.Store on MongoDB (go.mongodb.org/mongo-driver/v2).
//
// Requirements: a replica set (single-node is fine) because CreateInstance and
// CommitTransition use multi-document transactions. Clients should connect with
// directConnection=true in dev (see docker-compose.yml).
//
// Transactions are run manually (StartTransaction/CommitTransaction) instead of
// Session.WithTransaction, so write conflicts surface immediately as
// ports.ErrVersionConflict to the engine's bounded retry loop rather than being
// retried internally by the driver for up to 120 s.
package mongodb

import (
	"context"
	"errors"
	"fmt"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"go.mongodb.org/mongo-driver/v2/mongo/readconcern"
	"go.mongodb.org/mongo-driver/v2/mongo/readpref"
	"go.mongodb.org/mongo-driver/v2/mongo/writeconcern"

	"github.com/faizulg/workflow-engine/internal/ports"
)

type Config struct {
	URI      string
	Database string
}

// DefaultDatabase is used when Config.Database is empty.
const DefaultDatabase = "workflow"

const (
	collDefinitions = "workflow_definitions"
	collInstances   = "workflow_instances"
	collVotes       = "approval_votes"
	collAudit       = "audit_logs"
	collOutbox      = "outbox_events"
)

// Store is the MongoDB implementation of ports.Store.
type Store struct {
	client *mongo.Client
	db     *mongo.Database

	definitions *mongo.Collection
	instances   *mongo.Collection
	votes       *mongo.Collection
	audit       *mongo.Collection
	outbox      *mongo.Collection
}

var _ ports.Store = (*Store)(nil)

// Open creates a client for cfg.URI. It does not contact the server (call Ping or
// Init for that). The URI is used as given; for the dev single-node replica set it
// must contain directConnection=true.
func Open(ctx context.Context, cfg Config) (ports.Store, error) {
	return open(cfg)
}

func open(cfg Config) (*Store, error) {
	if cfg.URI == "" {
		return nil, errors.New("mongodb: empty URI")
	}
	dbName := cfg.Database
	if dbName == "" {
		dbName = DefaultDatabase
	}
	opts := options.Client().ApplyURI(cfg.URI).SetBSONOptions(&options.BSONOptions{
		// Nested documents inside free-form maps decode as map[string]any instead of bson.D.
		DefaultDocumentMap: true,
		// Generic binary decodes as []byte (normalize handles bson.Binary too).
		BinaryAsSlice: true,
	})
	client, err := mongo.Connect(opts)
	if err != nil {
		return nil, fmt.Errorf("mongodb: connect: %w", err)
	}
	db := client.Database(dbName)
	return &Store{
		client:      client,
		db:          db,
		definitions: db.Collection(collDefinitions),
		instances:   db.Collection(collInstances),
		votes:       db.Collection(collVotes),
		audit:       db.Collection(collAudit),
		outbox:      db.Collection(collOutbox),
	}, nil
}

// Init creates all collections and indexes. Creating indexes implicitly creates the
// collections, which must exist before any transaction writes to them. Idempotent:
// re-creating an identical index is a no-op on the server.
func (s *Store) Init(ctx context.Context) error {
	specs := []struct {
		coll   *mongo.Collection
		models []mongo.IndexModel
	}{
		{s.definitions, []mongo.IndexModel{{
			Keys:    bson.D{{Key: "workflow_id", Value: 1}, {Key: "version", Value: 1}},
			Options: options.Index().SetName("uq_definitions_workflow_version").SetUnique(true),
		}}},
		{s.instances, []mongo.IndexModel{{
			Keys:    bson.D{{Key: "entity_type", Value: 1}, {Key: "entity_id", Value: 1}, {Key: "created_at", Value: 1}},
			Options: options.Index().SetName("idx_instances_entity"),
		}}},
		{s.votes, []mongo.IndexModel{
			{
				Keys:    bson.D{{Key: "instance_id", Value: 1}, {Key: "round_key", Value: 1}, {Key: "actor_id", Value: 1}},
				Options: options.Index().SetName(voteRoundIndex).SetUnique(true),
			},
			{
				Keys:    bson.D{{Key: "instance_id", Value: 1}, {Key: "voted_at", Value: 1}},
				Options: options.Index().SetName("idx_votes_instance_voted_at"),
			},
		}},
		{s.audit, []mongo.IndexModel{{
			Keys:    bson.D{{Key: "instance_id", Value: 1}, {Key: "occurred_at", Value: 1}, {Key: "_id", Value: 1}},
			Options: options.Index().SetName("idx_audit_instance"),
		}}},
		{s.outbox, []mongo.IndexModel{
			{
				Keys:    bson.D{{Key: "status", Value: 1}, {Key: "next_retry_at", Value: 1}},
				Options: options.Index().SetName("idx_outbox_pending"),
			},
			{
				Keys:    bson.D{{Key: "status", Value: 1}, {Key: "locked_until", Value: 1}},
				Options: options.Index().SetName("idx_outbox_locked"),
			},
		}},
	}
	for _, sp := range specs {
		if _, err := sp.coll.Indexes().CreateMany(ctx, sp.models); err != nil {
			return fmt.Errorf("mongodb: init indexes on %s: %w", sp.coll.Name(), err)
		}
	}
	return nil
}

func (s *Store) Ping(ctx context.Context) error {
	if err := s.client.Ping(ctx, readpref.Primary()); err != nil {
		return fmt.Errorf("mongodb: ping: %w", err)
	}
	return nil
}

func (s *Store) Close(ctx context.Context) error {
	if err := s.client.Disconnect(ctx); err != nil {
		return fmt.Errorf("mongodb: disconnect: %w", err)
	}
	return nil
}

func txnOptions() *options.TransactionOptionsBuilder {
	return options.Transaction().
		SetReadConcern(readconcern.Snapshot()).
		SetWriteConcern(writeconcern.Majority()).
		SetReadPreference(readpref.Primary())
}

func readTxnOptions() *options.TransactionOptionsBuilder {
	return options.Transaction().
		SetReadConcern(readconcern.Local()).
		SetReadPreference(readpref.Primary())
}

// inTxn runs fn in a manual multi-document transaction. fn must use the context it
// is given for every operation. On any fn error the transaction is aborted. Errors
// are translated with mapTxnError (write conflicts / transient errors become
// ports.ErrVersionConflict). An UnknownTransactionCommitResult is retried once
// (commitTransaction may be retried for the same session/transaction).
func (s *Store) inTxn(ctx context.Context, op string, fn func(sctx context.Context) error) error {
	sess, err := s.client.StartSession()
	if err != nil {
		return fmt.Errorf("mongodb: %s: start session: %w", op, err)
	}
	defer sess.EndSession(context.WithoutCancel(ctx))

	if err := sess.StartTransaction(txnOptions()); err != nil {
		return fmt.Errorf("mongodb: %s: start transaction: %w", op, err)
	}
	sctx := mongo.NewSessionContext(ctx, sess)

	if err := fn(sctx); err != nil {
		_ = sess.AbortTransaction(context.WithoutCancel(ctx))
		return mapTxnError(op, err)
	}

	err = sess.CommitTransaction(sctx)
	if err != nil && hasErrorLabel(err, labelUnknownCommitState) {
		err = sess.CommitTransaction(sctx)
	}
	if err != nil {
		return mapTxnError(op+": commit", err)
	}
	return nil
}
