package postgres_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/faizulg/workflow-engine/internal/adapters/postgres"
	"github.com/faizulg/workflow-engine/internal/ports"
	"github.com/faizulg/workflow-engine/internal/storetest"
)

func integrationDSN(t *testing.T) string {
	t.Helper()
	dsn := os.Getenv("TEST_POSTGRES_DSN")
	if dsn == "" {
		if os.Getenv("REQUIRE_INTEGRATION") == "1" {
			t.Fatal("TEST_POSTGRES_DSN is not set but REQUIRE_INTEGRATION=1")
		}
		t.Skip("TEST_POSTGRES_DSN not set; skipping PostgreSQL integration tests")
	}
	return dsn
}

// newSchemaStore opens a store on a fresh schema t_<hex>, runs Init (twice, to prove
// idempotency) and drops the schema on cleanup.
func newSchemaStore(t *testing.T, dsn string) ports.Store {
	t.Helper()
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		t.Fatal(err)
	}
	schema := "t_" + hex.EncodeToString(buf)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	st, err := postgres.Open(ctx, postgres.Config{DSN: dsn, Schema: schema})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_ = st.Close(ctx)
		conn, err := pgx.Connect(ctx, dsn)
		if err != nil {
			t.Errorf("cleanup connect: %v", err)
			return
		}
		defer func() { _ = conn.Close(ctx) }()
		if _, err := conn.Exec(ctx, "DROP SCHEMA IF EXISTS "+pgx.Identifier{schema}.Sanitize()+" CASCADE"); err != nil {
			t.Errorf("cleanup drop schema %s: %v", schema, err)
		}
	})
	for i := 0; i < 2; i++ {
		if err := st.Init(ctx); err != nil {
			t.Fatalf("init #%d: %v", i+1, err)
		}
	}
	return st
}

func TestPostgresStoreContract(t *testing.T) {
	dsn := integrationDSN(t)
	storetest.Run(t, func(t *testing.T) ports.Store { return newSchemaStore(t, dsn) })
}
