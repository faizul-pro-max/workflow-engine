package mongodb

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/faizulg/workflow-engine/internal/ports"
	"github.com/faizulg/workflow-engine/internal/storetest"
)

// TestStoreContract runs the shared contract suite against a real MongoDB replica
// set (TEST_MONGO_URI, e.g. mongodb://localhost:27017/?directConnection=true).
// Every subtest gets its own database wf_test_<hex>, dropped in cleanup.
func TestStoreContract(t *testing.T) {
	uri := os.Getenv("TEST_MONGO_URI")
	if uri == "" {
		if os.Getenv("REQUIRE_INTEGRATION") == "1" {
			t.Fatal("TEST_MONGO_URI is not set but REQUIRE_INTEGRATION=1")
		}
		t.Skip("TEST_MONGO_URI not set; skipping MongoDB integration tests")
	}

	storetest.Run(t, func(t *testing.T) ports.Store {
		t.Helper()
		var b [8]byte
		_, err := rand.Read(b[:])
		require.NoError(t, err)
		dbName := "wf_test_" + hex.EncodeToString(b[:])

		s, err := open(Config{URI: uri, Database: dbName})
		require.NoError(t, err)

		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		t.Cleanup(func() {
			cctx, ccancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer ccancel()
			if err := s.db.Drop(cctx); err != nil {
				t.Errorf("drop database %s: %v", dbName, err)
			}
			if err := s.Close(cctx); err != nil {
				t.Errorf("close: %v", err)
			}
		})
		require.NoError(t, s.Ping(ctx))
		require.NoError(t, s.Init(ctx))
		require.NoError(t, s.Init(ctx), "Init must be idempotent")
		return s
	})
}
