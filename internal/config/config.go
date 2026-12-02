// Package config loads and validates the server configuration from the environment (PLAN §1.5).
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// Supported DB_DRIVER values.
const (
	DriverPostgres = "postgres"
	DriverMongo    = "mongo"
	DriverMemory   = "memory"
)

// Config is the fully parsed server configuration.
type Config struct {
	HTTPAddr    string
	DBDriver    string
	AutoMigrate bool

	PostgresDSN    string
	PostgresSchema string
	MongoURI       string
	MongoDatabase  string

	APIToken           string
	RequireTenant      bool
	CORSAllowedOrigins []string

	EngineMaxRetries int

	WebhookURL     string
	WebhookSecret  string
	WebhookTimeout time.Duration

	OutboxPollInterval time.Duration
	OutboxBatchSize    int
	OutboxLease        time.Duration
	OutboxConcurrency  int
	OutboxMaxAttempts  int
	OutboxBackoffBase  time.Duration
	OutboxBackoffMax   time.Duration

	LogLevel slog.Level
}

// RelayEnabled reports whether the outbox relay should run (WEBHOOK_URL set).
func (c Config) RelayEnabled() bool { return c.WebhookURL != "" }

// Load reads the process environment.
func Load() (Config, error) { return LoadFrom(os.Getenv) }

// LoadFrom reads configuration through getenv (empty string == unset) and validates it.
// All problems are reported together (errors.Join).
func LoadFrom(getenv func(string) string) (Config, error) {
	p := parser{getenv: getenv}
	c := Config{
		HTTPAddr:    p.str("HTTP_ADDR", ":8080"),
		DBDriver:    strings.ToLower(p.str("DB_DRIVER", DriverPostgres)),
		AutoMigrate: p.boolean("AUTO_MIGRATE", true),

		PostgresDSN:    p.str("POSTGRES_DSN", "postgres://workflow:workflow@localhost:5432/workflow?sslmode=disable"),
		PostgresSchema: p.str("POSTGRES_SCHEMA", ""),
		MongoURI:       p.str("MONGO_URI", "mongodb://localhost:27017/?directConnection=true"),
		MongoDatabase:  p.str("MONGO_DATABASE", "workflow"),

		APIToken:           p.str("API_TOKEN", ""),
		RequireTenant:      p.boolean("REQUIRE_TENANT", false),
		CORSAllowedOrigins: splitList(p.str("CORS_ALLOWED_ORIGINS", "http://localhost:5173")),

		EngineMaxRetries: p.integer("ENGINE_MAX_RETRIES", 5),

		WebhookURL:     p.str("WEBHOOK_URL", ""),
		WebhookSecret:  p.str("WEBHOOK_SECRET", ""),
		WebhookTimeout: p.duration("WEBHOOK_TIMEOUT", 10*time.Second),

		OutboxPollInterval: p.duration("OUTBOX_POLL_INTERVAL", time.Second),
		OutboxBatchSize:    p.integer("OUTBOX_BATCH_SIZE", 20),
		OutboxLease:        p.duration("OUTBOX_LEASE", 30*time.Second),
		OutboxConcurrency:  p.integer("OUTBOX_CONCURRENCY", 4),
		OutboxMaxAttempts:  p.integer("OUTBOX_MAX_ATTEMPTS", 8),
		OutboxBackoffBase:  p.duration("OUTBOX_BACKOFF_BASE", time.Second),
		OutboxBackoffMax:   p.duration("OUTBOX_BACKOFF_MAX", 5*time.Minute),

		LogLevel: p.level("LOG_LEVEL", slog.LevelInfo),
	}
	errs := p.errs
	errs = append(errs, c.validate()...)
	if len(errs) > 0 {
		return Config{}, fmt.Errorf("invalid configuration: %w", errors.Join(errs...))
	}
	return c, nil
}

func (c Config) validate() []error {
	var errs []error
	bad := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }

	switch c.DBDriver {
	case DriverPostgres:
		if c.PostgresDSN == "" {
			bad("POSTGRES_DSN is required when DB_DRIVER=postgres")
		}
	case DriverMongo:
		if c.MongoURI == "" {
			bad("MONGO_URI is required when DB_DRIVER=mongo")
		}
		if c.MongoDatabase == "" {
			bad("MONGO_DATABASE is required when DB_DRIVER=mongo")
		}
	case DriverMemory:
	default:
		bad("DB_DRIVER %q is not supported (postgres | mongo | memory)", c.DBDriver)
	}
	if c.HTTPAddr == "" {
		bad("HTTP_ADDR must not be empty")
	}
	if c.EngineMaxRetries < 0 {
		bad("ENGINE_MAX_RETRIES must be >= 0")
	}
	if c.WebhookURL != "" {
		u, err := url.Parse(c.WebhookURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			bad("WEBHOOK_URL %q must be an absolute http(s) URL", c.WebhookURL)
		}
		if c.WebhookSecret == "" {
			bad("WEBHOOK_SECRET is required when WEBHOOK_URL is set")
		}
	}
	positive := map[string]time.Duration{
		"WEBHOOK_TIMEOUT":      c.WebhookTimeout,
		"OUTBOX_POLL_INTERVAL": c.OutboxPollInterval,
		"OUTBOX_LEASE":         c.OutboxLease,
		"OUTBOX_BACKOFF_BASE":  c.OutboxBackoffBase,
		"OUTBOX_BACKOFF_MAX":   c.OutboxBackoffMax,
	}
	for _, k := range []string{"WEBHOOK_TIMEOUT", "OUTBOX_POLL_INTERVAL", "OUTBOX_LEASE", "OUTBOX_BACKOFF_BASE", "OUTBOX_BACKOFF_MAX"} {
		if positive[k] <= 0 {
			bad("%s must be > 0", k)
		}
	}
	if c.OutboxLease <= c.WebhookTimeout {
		bad("OUTBOX_LEASE (%s) must be greater than WEBHOOK_TIMEOUT (%s)", c.OutboxLease, c.WebhookTimeout)
	}
	if c.OutboxBackoffMax < c.OutboxBackoffBase {
		bad("OUTBOX_BACKOFF_MAX (%s) must be >= OUTBOX_BACKOFF_BASE (%s)", c.OutboxBackoffMax, c.OutboxBackoffBase)
	}
	if c.OutboxBatchSize < 1 {
		bad("OUTBOX_BATCH_SIZE must be >= 1")
	}
	if c.OutboxConcurrency < 1 {
		bad("OUTBOX_CONCURRENCY must be >= 1")
	}
	if c.OutboxMaxAttempts < 1 {
		bad("OUTBOX_MAX_ATTEMPTS must be >= 1")
	}
	return errs
}

type parser struct {
	getenv func(string) string
	errs   []error
}

func (p *parser) str(key, def string) string {
	if v := strings.TrimSpace(p.getenv(key)); v != "" {
		return v
	}
	return def
}

func (p *parser) boolean(key string, def bool) bool {
	v := strings.TrimSpace(p.getenv(key))
	if v == "" {
		return def
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		p.errs = append(p.errs, fmt.Errorf("%s: %q is not a boolean", key, v))
		return def
	}
	return b
}

func (p *parser) integer(key string, def int) int {
	v := strings.TrimSpace(p.getenv(key))
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		p.errs = append(p.errs, fmt.Errorf("%s: %q is not an integer", key, v))
		return def
	}
	return n
}

func (p *parser) duration(key string, def time.Duration) time.Duration {
	v := strings.TrimSpace(p.getenv(key))
	if v == "" {
		return def
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		p.errs = append(p.errs, fmt.Errorf("%s: %q is not a duration (e.g. 10s, 5m)", key, v))
		return def
	}
	return d
}

func (p *parser) level(key string, def slog.Level) slog.Level {
	v := strings.TrimSpace(p.getenv(key))
	if v == "" {
		return def
	}
	var l slog.Level
	if err := l.UnmarshalText([]byte(v)); err != nil {
		p.errs = append(p.errs, fmt.Errorf("%s: %q is not a log level (debug | info | warn | error)", key, v))
		return def
	}
	return l
}

func splitList(s string) []string {
	out := []string{}
	for _, part := range strings.Split(s, ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}
