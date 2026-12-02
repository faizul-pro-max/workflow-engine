// Package postgres implements ports.Store on PostgreSQL using pgx/v5.
package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/faizulg/workflow-engine/internal/ports"
)

type Config struct {
	DSN      string
	Schema   string // optional: created in Init if missing; set as search_path on every conn
	MaxConns int32  // 0 => pgxpool default
}

// Store is the PostgreSQL implementation of ports.Store.
type Store struct {
	pool   *pgxpool.Pool
	schema string
}

var _ ports.Store = (*Store)(nil)

// Open parses the DSN and creates a connection pool. It does not connect eagerly;
// call Ping or Init to verify connectivity. If cfg.Schema is set, every pooled
// connection uses it as its search_path (the schema itself is created by Init).
func Open(ctx context.Context, cfg Config) (ports.Store, error) {
	pcfg, err := pgxpool.ParseConfig(cfg.DSN)
	if err != nil {
		return nil, fmt.Errorf("postgres: parse config: %w", err)
	}
	if cfg.MaxConns > 0 {
		pcfg.MaxConns = cfg.MaxConns
	}
	if cfg.Schema != "" {
		if pcfg.ConnConfig.RuntimeParams == nil {
			pcfg.ConnConfig.RuntimeParams = map[string]string{}
		}
		pcfg.ConnConfig.RuntimeParams["search_path"] = quoteIdent(cfg.Schema)
	}
	pool, err := pgxpool.NewWithConfig(ctx, pcfg)
	if err != nil {
		return nil, fmt.Errorf("postgres: create pool: %w", err)
	}
	return &Store{pool: pool, schema: cfg.Schema}, nil
}

// Ping checks connectivity.
func (s *Store) Ping(ctx context.Context) error {
	if err := s.pool.Ping(ctx); err != nil {
		return fmt.Errorf("postgres: ping: %w", err)
	}
	return nil
}

// Close closes the pool. It blocks until all acquired connections are released.
func (s *Store) Close(ctx context.Context) error {
	s.pool.Close()
	return nil
}

// quoteIdent quotes an identifier for safe interpolation into SQL.
func quoteIdent(name string) string { return pgx.Identifier{name}.Sanitize() }

const (
	pgUniqueViolation     = "23505"
	pgForeignKeyViolation = "23503"

	constraintVoteRoundActor = "uq_votes_round_actor"
)

// mapWriteErr translates PostgreSQL constraint violations into ports sentinel errors.
// fkErr is returned for foreign-key violations (nil => wrap the original error).
func mapWriteErr(op string, err error, fkErr error) error {
	if err == nil {
		return nil
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case pgUniqueViolation:
			if pgErr.ConstraintName == constraintVoteRoundActor {
				return fmt.Errorf("postgres: %s: %w", op, ports.ErrDuplicateVote)
			}
			return fmt.Errorf("postgres: %s: %w (constraint %s)", op, ports.ErrAlreadyExists, pgErr.ConstraintName)
		case pgForeignKeyViolation:
			if fkErr != nil {
				return fmt.Errorf("postgres: %s: %w (constraint %s)", op, fkErr, pgErr.ConstraintName)
			}
		}
	}
	return fmt.Errorf("postgres: %s: %w", op, err)
}

// mapReadErr translates pgx.ErrNoRows into ports.ErrNotFound.
func mapReadErr(op string, err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("postgres: %s: %w", op, ports.ErrNotFound)
	}
	return fmt.Errorf("postgres: %s: %w", op, err)
}

// querier is satisfied by *pgxpool.Pool and pgx.Tx.
type querier interface {
	Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func isNoRows(err error) bool { return errors.Is(err, pgx.ErrNoRows) }
