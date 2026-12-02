package config

import (
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestDefaults(t *testing.T) {
	c, err := LoadFrom(env(nil))
	require.NoError(t, err)
	require.Equal(t, ":8080", c.HTTPAddr)
	require.Equal(t, DriverPostgres, c.DBDriver)
	require.True(t, c.AutoMigrate)
	require.Equal(t, "postgres://workflow:workflow@localhost:5432/workflow?sslmode=disable", c.PostgresDSN)
	require.Equal(t, "", c.PostgresSchema)
	require.Equal(t, "mongodb://localhost:27017/?directConnection=true", c.MongoURI)
	require.Equal(t, "workflow", c.MongoDatabase)
	require.Equal(t, "", c.APIToken)
	require.False(t, c.RequireTenant)
	require.Equal(t, []string{"http://localhost:5173"}, c.CORSAllowedOrigins)
	require.Equal(t, 5, c.EngineMaxRetries)
	require.False(t, c.RelayEnabled())
	require.Equal(t, 10*time.Second, c.WebhookTimeout)
	require.Equal(t, time.Second, c.OutboxPollInterval)
	require.Equal(t, 20, c.OutboxBatchSize)
	require.Equal(t, 30*time.Second, c.OutboxLease)
	require.Equal(t, 4, c.OutboxConcurrency)
	require.Equal(t, 8, c.OutboxMaxAttempts)
	require.Equal(t, time.Second, c.OutboxBackoffBase)
	require.Equal(t, 5*time.Minute, c.OutboxBackoffMax)
	require.Equal(t, slog.LevelInfo, c.LogLevel)
}

func TestOverrides(t *testing.T) {
	c, err := LoadFrom(env(map[string]string{
		"HTTP_ADDR": ":9000", "DB_DRIVER": "MONGO", "AUTO_MIGRATE": "false", "POSTGRES_SCHEMA": "e2e_1",
		"MONGO_DATABASE": "wf2", "API_TOKEN": "tok", "REQUIRE_TENANT": "true",
		"CORS_ALLOWED_ORIGINS": " http://a.test , *,, ", "ENGINE_MAX_RETRIES": "0",
		"WEBHOOK_URL": "http://receiver:9090/hook", "WEBHOOK_SECRET": "s3",
		"WEBHOOK_TIMEOUT": "2s", "OUTBOX_POLL_INTERVAL": "250ms", "OUTBOX_BATCH_SIZE": "50",
		"OUTBOX_LEASE": "5s", "OUTBOX_CONCURRENCY": "8", "OUTBOX_MAX_ATTEMPTS": "3",
		"OUTBOX_BACKOFF_BASE": "100ms", "OUTBOX_BACKOFF_MAX": "1s", "LOG_LEVEL": "debug",
	}))
	require.NoError(t, err)
	require.Equal(t, ":9000", c.HTTPAddr)
	require.Equal(t, DriverMongo, c.DBDriver)
	require.False(t, c.AutoMigrate)
	require.Equal(t, "e2e_1", c.PostgresSchema)
	require.Equal(t, "wf2", c.MongoDatabase)
	require.Equal(t, "tok", c.APIToken)
	require.True(t, c.RequireTenant)
	require.Equal(t, []string{"http://a.test", "*"}, c.CORSAllowedOrigins)
	require.Equal(t, 0, c.EngineMaxRetries)
	require.True(t, c.RelayEnabled())
	require.Equal(t, "s3", c.WebhookSecret)
	require.Equal(t, 2*time.Second, c.WebhookTimeout)
	require.Equal(t, 250*time.Millisecond, c.OutboxPollInterval)
	require.Equal(t, 50, c.OutboxBatchSize)
	require.Equal(t, 5*time.Second, c.OutboxLease)
	require.Equal(t, 8, c.OutboxConcurrency)
	require.Equal(t, 3, c.OutboxMaxAttempts)
	require.Equal(t, 100*time.Millisecond, c.OutboxBackoffBase)
	require.Equal(t, time.Second, c.OutboxBackoffMax)
	require.Equal(t, slog.LevelDebug, c.LogLevel)
}

func TestMemoryDriver(t *testing.T) {
	c, err := LoadFrom(env(map[string]string{"DB_DRIVER": "memory"}))
	require.NoError(t, err)
	require.Equal(t, DriverMemory, c.DBDriver)
}

func TestValidationErrors(t *testing.T) {
	cases := map[string]struct {
		env  map[string]string
		want string
	}{
		"unknown driver":     {map[string]string{"DB_DRIVER": "mysql"}, "DB_DRIVER"},
		"secret missing":     {map[string]string{"WEBHOOK_URL": "http://x/hook"}, "WEBHOOK_SECRET is required"},
		"bad url":            {map[string]string{"WEBHOOK_URL": "not a url", "WEBHOOK_SECRET": "s"}, "WEBHOOK_URL"},
		"relative url":       {map[string]string{"WEBHOOK_URL": "/hook", "WEBHOOK_SECRET": "s"}, "WEBHOOK_URL"},
		"lease == timeout":   {map[string]string{"OUTBOX_LEASE": "10s"}, "OUTBOX_LEASE"},
		"lease < timeout":    {map[string]string{"OUTBOX_LEASE": "5s", "WEBHOOK_TIMEOUT": "6s"}, "must be greater than WEBHOOK_TIMEOUT"},
		"bad duration":       {map[string]string{"WEBHOOK_TIMEOUT": "ten"}, "WEBHOOK_TIMEOUT"},
		"zero poll":          {map[string]string{"OUTBOX_POLL_INTERVAL": "0s"}, "OUTBOX_POLL_INTERVAL must be > 0"},
		"bad bool":           {map[string]string{"AUTO_MIGRATE": "maybe"}, "AUTO_MIGRATE"},
		"bad int":            {map[string]string{"OUTBOX_BATCH_SIZE": "lots"}, "OUTBOX_BATCH_SIZE"},
		"zero batch":         {map[string]string{"OUTBOX_BATCH_SIZE": "0"}, "OUTBOX_BATCH_SIZE must be >= 1"},
		"zero concurrency":   {map[string]string{"OUTBOX_CONCURRENCY": "0"}, "OUTBOX_CONCURRENCY"},
		"zero max attempts":  {map[string]string{"OUTBOX_MAX_ATTEMPTS": "0"}, "OUTBOX_MAX_ATTEMPTS"},
		"negative retries":   {map[string]string{"ENGINE_MAX_RETRIES": "-1"}, "ENGINE_MAX_RETRIES"},
		"backoff max < base": {map[string]string{"OUTBOX_BACKOFF_BASE": "10s", "OUTBOX_BACKOFF_MAX": "1s"}, "OUTBOX_BACKOFF_MAX"},
		"bad log level":      {map[string]string{"LOG_LEVEL": "loud"}, "LOG_LEVEL"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := LoadFrom(env(tc.env))
			require.Error(t, err)
			require.Contains(t, err.Error(), tc.want)
		})
	}
}

func TestMultipleErrorsReported(t *testing.T) {
	_, err := LoadFrom(env(map[string]string{"DB_DRIVER": "x", "WEBHOOK_URL": "http://h/", "OUTBOX_BATCH_SIZE": "0"}))
	require.Error(t, err)
	require.Contains(t, err.Error(), "DB_DRIVER")
	require.Contains(t, err.Error(), "WEBHOOK_SECRET")
	require.Contains(t, err.Error(), "OUTBOX_BATCH_SIZE")
}

func TestLoadUsesProcessEnv(t *testing.T) {
	t.Setenv("HTTP_ADDR", ":1234")
	t.Setenv("DB_DRIVER", "memory")
	c, err := Load()
	require.NoError(t, err)
	require.Equal(t, ":1234", c.HTTPAddr)
}
