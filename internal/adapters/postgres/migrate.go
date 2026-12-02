package postgres

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

type migration struct {
	version string // file name, e.g. "0001_init.sql"
	sql     string
}

// loadMigrations returns the embedded migrations in lexical file-name order.
func loadMigrations() ([]migration, error) {
	entries, err := fs.ReadDir(migrationsFS, "migrations")
	if err != nil {
		return nil, err
	}
	var out []migration
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".sql") {
			continue
		}
		b, err := fs.ReadFile(migrationsFS, "migrations/"+e.Name())
		if err != nil {
			return nil, err
		}
		out = append(out, migration{version: e.Name(), sql: string(b)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].version < out[j].version })
	return out, nil
}

// Init is idempotent: it creates the schema (if configured), takes a session-level
// advisory lock keyed by the schema name so concurrent Init calls serialize, ensures
// schema_migrations exists, and applies each pending embedded migration in its own
// transaction.
func (s *Store) Init(ctx context.Context) (err error) {
	migs, err := loadMigrations()
	if err != nil {
		return fmt.Errorf("postgres: load migrations: %w", err)
	}

	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("postgres: init: acquire: %w", err)
	}
	defer conn.Release()

	lockKey := "workflow-engine:migrate:" + s.schema
	if _, err := conn.Exec(ctx, "SELECT pg_advisory_lock(hashtext($1))", lockKey); err != nil {
		return fmt.Errorf("postgres: init: advisory lock: %w", err)
	}
	defer func() {
		// Use a fresh context so the lock is released even if ctx was cancelled.
		// If unlocking fails, destroy the connection so the session lock cannot leak.
		if _, uerr := conn.Exec(context.WithoutCancel(ctx), "SELECT pg_advisory_unlock(hashtext($1))", lockKey); uerr != nil {
			_ = conn.Conn().Close(context.WithoutCancel(ctx))
			if err == nil {
				err = fmt.Errorf("postgres: init: advisory unlock: %w", uerr)
			}
		}
	}()

	if s.schema != "" {
		if _, err := conn.Exec(ctx, "CREATE SCHEMA IF NOT EXISTS "+quoteIdent(s.schema)); err != nil {
			return fmt.Errorf("postgres: init: create schema: %w", err)
		}
		// Same value as the connection's RuntimeParams; re-set explicitly so the
		// freshly created schema is definitely the creation target on this session.
		if _, err := conn.Exec(ctx, "SET search_path TO "+quoteIdent(s.schema)); err != nil {
			return fmt.Errorf("postgres: init: set search_path: %w", err)
		}
	}

	const createMigrationsTable = `CREATE TABLE IF NOT EXISTS schema_migrations (
		version    TEXT PRIMARY KEY,
		applied_at TIMESTAMPTZ NOT NULL DEFAULT now())`
	if _, err := conn.Exec(ctx, createMigrationsTable); err != nil {
		return fmt.Errorf("postgres: init: create schema_migrations: %w", err)
	}

	for _, m := range migs {
		if err := applyMigration(ctx, conn.Conn(), m); err != nil {
			return err
		}
	}
	return nil
}

func applyMigration(ctx context.Context, conn *pgx.Conn, m migration) error {
	tx, err := conn.Begin(ctx)
	if err != nil {
		return fmt.Errorf("postgres: migration %s: begin: %w", m.version, err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var one int
	err = tx.QueryRow(ctx, "SELECT 1 FROM schema_migrations WHERE version = $1", m.version).Scan(&one)
	switch {
	case err == nil:
		return nil // already applied
	case !errors.Is(err, pgx.ErrNoRows):
		return fmt.Errorf("postgres: migration %s: check: %w", m.version, err)
	}

	// No arguments => pgx uses the simple protocol, which permits multiple statements.
	if _, err := tx.Exec(ctx, m.sql); err != nil {
		return fmt.Errorf("postgres: migration %s: apply: %w", m.version, err)
	}
	if _, err := tx.Exec(ctx, "INSERT INTO schema_migrations (version) VALUES ($1)", m.version); err != nil {
		return fmt.Errorf("postgres: migration %s: record: %w", m.version, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("postgres: migration %s: commit: %w", m.version, err)
	}
	return nil
}
