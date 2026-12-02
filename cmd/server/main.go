// Command server runs the workflow engine HTTP API and the outbox relay.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/faizulg/workflow-engine/internal/adapters/memory"
	"github.com/faizulg/workflow-engine/internal/adapters/mongodb"
	"github.com/faizulg/workflow-engine/internal/adapters/postgres"
	"github.com/faizulg/workflow-engine/internal/api"
	"github.com/faizulg/workflow-engine/internal/config"
	"github.com/faizulg/workflow-engine/internal/engine"
	"github.com/faizulg/workflow-engine/internal/outbox"
	"github.com/faizulg/workflow-engine/internal/ports"
	"github.com/faizulg/workflow-engine/internal/rules"
)

const (
	startupTimeout  = 60 * time.Second
	shutdownTimeout = 10 * time.Second
)

func main() {
	if err := run(); err != nil {
		slog.Error("server exited with error", "error", err)
		os.Exit(1)
	}
}

func run() error {
	// 1. Config and logging.
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: cfg.LogLevel}))
	slog.SetDefault(logger)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// 2. Store (+ migrations).
	store, err := openStore(ctx, cfg)
	if err != nil {
		return err
	}
	defer func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		if err := store.Close(closeCtx); err != nil {
			logger.Error("store close failed", "error", err)
		}
		logger.Info("store closed")
	}()
	if cfg.AutoMigrate {
		initCtx, cancel := context.WithTimeout(ctx, startupTimeout)
		err := store.Init(initCtx)
		cancel()
		if err != nil {
			return fmt.Errorf("store init: %w", err)
		}
		logger.Info("store initialised", "driver", cfg.DBDriver)
	}

	// 3. Engine and API.
	eval, err := rules.NewCELEvaluator()
	if err != nil {
		return fmt.Errorf("cel evaluator: %w", err)
	}
	eng := engine.New(store, eval, engine.Options{
		MaxRetries:        cfg.EngineMaxRetries,
		OutboxMaxAttempts: cfg.OutboxMaxAttempts,
		Logger:            logger,
	})
	handler := api.NewServer(eng, api.Options{
		APIToken:           cfg.APIToken,
		RequireTenant:      cfg.RequireTenant,
		CORSAllowedOrigins: cfg.CORSAllowedOrigins,
		Ready:              store.Ping,
		Logger:             logger,
	})

	// 4. Outbox relay.
	relayCtx, stopRelay := context.WithCancel(context.Background())
	defer stopRelay()
	relayDone := make(chan struct{})
	if cfg.RelayEnabled() {
		sender := &outbox.WebhookSender{
			URL:    cfg.WebhookURL,
			Secret: []byte(cfg.WebhookSecret),
			Client: &http.Client{Timeout: cfg.WebhookTimeout},
		}
		relay := outbox.NewRelay(store, sender, outbox.Config{
			PollInterval:  cfg.OutboxPollInterval,
			LeaseDuration: cfg.OutboxLease,
			BatchSize:     cfg.OutboxBatchSize,
			Concurrency:   cfg.OutboxConcurrency,
			BackoffBase:   cfg.OutboxBackoffBase,
			BackoffMax:    cfg.OutboxBackoffMax,
			SendTimeout:   cfg.WebhookTimeout,
		}, time.Now, logger.With("component", "outbox"))
		go func() {
			defer close(relayDone)
			_ = relay.Run(relayCtx)
		}()
	} else {
		close(relayDone)
		logger.Warn("WEBHOOK_URL is not set: outbox relay not started; messages stay PENDING")
	}

	// 5. HTTP server with graceful shutdown.
	srv := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
		ErrorLog:          slog.NewLogLogger(logger.Handler(), slog.LevelWarn),
	}
	serveErr := make(chan error, 1)
	go func() {
		logger.Info("http server listening", "addr", cfg.HTTPAddr, "driver", cfg.DBDriver, "relay", cfg.RelayEnabled())
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serveErr <- err
		}
		close(serveErr)
	}()

	var runErr error
	select {
	case <-ctx.Done():
		logger.Info("shutdown signal received")
	case err := <-serveErr:
		if err != nil {
			runErr = fmt.Errorf("http server: %w", err)
		}
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		logger.Error("http shutdown failed", "error", err)
	}
	stopRelay()
	select {
	case <-relayDone:
	case <-shutdownCtx.Done():
		logger.Warn("outbox relay did not stop in time")
	}
	return runErr // deferred: store.Close
}

func openStore(ctx context.Context, cfg config.Config) (ports.Store, error) {
	openCtx, cancel := context.WithTimeout(ctx, startupTimeout)
	defer cancel()
	switch cfg.DBDriver {
	case config.DriverMemory:
		return memory.New(), nil
	case config.DriverPostgres:
		s, err := postgres.Open(openCtx, postgres.Config{DSN: cfg.PostgresDSN, Schema: cfg.PostgresSchema})
		if err != nil {
			return nil, fmt.Errorf("open postgres: %w", err)
		}
		return s, nil
	case config.DriverMongo:
		s, err := mongodb.Open(openCtx, mongodb.Config{URI: cfg.MongoURI, Database: cfg.MongoDatabase})
		if err != nil {
			return nil, fmt.Errorf("open mongo: %w", err)
		}
		return s, nil
	default:
		return nil, fmt.Errorf("unsupported DB_DRIVER %q", cfg.DBDriver)
	}
}
