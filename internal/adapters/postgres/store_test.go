package postgres

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"

	"github.com/faizulg/workflow-engine/internal/ports"
)

// These tests need no database.

func TestLoadMigrations(t *testing.T) {
	migs, err := loadMigrations()
	require.NoError(t, err)
	require.NotEmpty(t, migs)
	require.Equal(t, "0001_init.sql", migs[0].version)
	for i := 1; i < len(migs); i++ {
		require.Less(t, migs[i-1].version, migs[i].version)
	}
	for _, tbl := range []string{"workflow_definitions", "workflow_instances", "approval_votes", "audit_logs", "outbox_events"} {
		require.Contains(t, migs[0].sql, "CREATE TABLE IF NOT EXISTS "+tbl)
	}
	require.Contains(t, migs[0].sql, "CONSTRAINT "+constraintVoteRoundActor+" UNIQUE")
}

func TestMapWriteErr(t *testing.T) {
	wrap := func(e *pgconn.PgError) error { return fmt.Errorf("batch: %w", e) }
	cases := []struct {
		name string
		err  error
		fk   error
		want error
	}{
		{"vote unique", wrap(&pgconn.PgError{Code: "23505", ConstraintName: "uq_votes_round_actor"}), nil, ports.ErrDuplicateVote},
		{"other unique", wrap(&pgconn.PgError{Code: "23505", ConstraintName: "workflow_instances_pkey"}), nil, ports.ErrAlreadyExists},
		{"fk mapped", wrap(&pgconn.PgError{Code: "23503"}), ports.ErrNotFound, ports.ErrNotFound},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			require.ErrorIs(t, mapWriteErr("op", c.err, c.fk), c.want)
		})
	}
	other := mapWriteErr("op", &pgconn.PgError{Code: "23503"}, nil)
	require.False(t, errors.Is(other, ports.ErrNotFound))
	require.NoError(t, mapWriteErr("op", nil, nil))
}

func TestOpenSetsSearchPath(t *testing.T) {
	st, err := Open(context.Background(), Config{
		DSN:      "postgres://u:p@127.0.0.1:1/db?sslmode=disable",
		Schema:   `My"Schema`,
		MaxConns: 3,
	})
	require.NoError(t, err)
	defer func() { _ = st.Close(context.Background()) }()
	cfg := st.(*Store).pool.Config()
	require.Equal(t, `"My""Schema"`, cfg.ConnConfig.RuntimeParams["search_path"])
	require.Equal(t, int32(3), cfg.MaxConns)
}

func TestOpenBadDSN(t *testing.T) {
	_, err := Open(context.Background(), Config{DSN: "postgres://%zz"})
	require.Error(t, err)
	require.True(t, strings.HasPrefix(err.Error(), "postgres:"))
}
