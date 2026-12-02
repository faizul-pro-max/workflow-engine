package outbox

import (
	"context"
	"errors"
	"log/slog"
	"math/rand/v2"
	"sync"
	"time"

	"github.com/faizulg/workflow-engine/internal/domain"
	"github.com/faizulg/workflow-engine/internal/ports"
)

// Config tunes the relay loop.
type Config struct {
	PollInterval  time.Duration // default 1s
	LeaseDuration time.Duration // default 30s; must exceed SendTimeout
	BatchSize     int           // default 20
	Concurrency   int           // default 4
	BackoffBase   time.Duration // default 1s
	BackoffMax    time.Duration // default 5m
	// SendTimeout bounds each delivery (per-message ctx). Default 10s.
	// ADDITION to the plan's Config: it carries WEBHOOK_TIMEOUT.
	SendTimeout time.Duration
}

func (c Config) withDefaults() Config {
	if c.PollInterval <= 0 {
		c.PollInterval = time.Second
	}
	if c.LeaseDuration <= 0 {
		c.LeaseDuration = 30 * time.Second
	}
	if c.BatchSize <= 0 {
		c.BatchSize = 20
	}
	if c.Concurrency <= 0 {
		c.Concurrency = 4
	}
	if c.BackoffBase <= 0 {
		c.BackoffBase = time.Second
	}
	if c.BackoffMax <= 0 {
		c.BackoffMax = 5 * time.Minute
	}
	if c.SendTimeout <= 0 {
		c.SendTimeout = 10 * time.Second
	}
	return c
}

// markTimeout bounds each Mark* call; Mark* runs on a context detached from the
// relay's cancellation so that finished deliveries are still recorded on shutdown.
const markTimeout = 5 * time.Second

// Relay claims due outbox messages and delivers them through a Sender.
type Relay struct {
	store  ports.OutboxStore
	sender Sender
	cfg    Config
	clock  func() time.Time
	log    *slog.Logger
	rnd    func() float64
}

// NewRelay builds a relay. A nil clock means time.Now; a nil logger means slog.Default().
func NewRelay(store ports.OutboxStore, sender Sender, cfg Config, clock func() time.Time, log *slog.Logger) *Relay {
	if clock == nil {
		clock = time.Now
	}
	if log == nil {
		log = slog.Default()
	}
	return &Relay{store: store, sender: sender, cfg: cfg.withDefaults(), clock: clock, log: log, rnd: rand.Float64}
}

func (r *Relay) now() time.Time { return r.clock().UTC().Truncate(time.Millisecond) }

// ProcessOnce claims one batch and delivers it with bounded concurrency. It returns
// the number of messages claimed. Only a claim failure is returned as an error;
// per-message failures are recorded via MarkRetry/MarkFailed and logged.
func (r *Relay) ProcessOnce(ctx context.Context) (int, error) {
	msgs, err := r.store.ClaimPending(ctx, r.cfg.BatchSize, r.cfg.LeaseDuration, r.now())
	if err != nil {
		return 0, err
	}
	if len(msgs) == 0 {
		return 0, nil
	}
	sem := make(chan struct{}, r.cfg.Concurrency)
	var wg sync.WaitGroup
	for _, m := range msgs {
		sem <- struct{}{}
		wg.Add(1)
		go func(m domain.OutboxMessage) {
			defer func() { <-sem; wg.Done() }()
			r.deliver(ctx, m)
		}(m)
	}
	wg.Wait()
	return len(msgs), nil
}

func (r *Relay) deliver(ctx context.Context, m domain.OutboxMessage) {
	log := r.log.With("message_id", m.MessageID, "event_type", m.EventType, "attempt", m.Attempts+1)

	sendCtx, cancel := context.WithTimeout(ctx, r.cfg.SendTimeout)
	sendErr := r.sender.Send(sendCtx, m)
	cancel()

	if sendErr != nil && ctx.Err() != nil {
		// Shutting down: do not count an aborted delivery as an attempt.
		// The lease expires and the message is redelivered later.
		log.Info("outbox delivery aborted by shutdown; left for lease expiry", "error", sendErr)
		return
	}

	markCtx, cancelMark := context.WithTimeout(context.WithoutCancel(ctx), markTimeout)
	defer cancelMark()
	now := r.now()

	var markErr error
	switch {
	case sendErr == nil:
		markErr = r.store.MarkSent(markCtx, m.MessageID, now)
		if markErr == nil {
			log.Debug("outbox message delivered")
		}
	default:
		n := m.Attempts + 1
		maxAttempts := m.MaxAttempts
		if maxAttempts <= 0 {
			maxAttempts = domain.DefaultOutboxMaxAttempts
		}
		if n >= maxAttempts {
			markErr = r.store.MarkFailed(markCtx, m.MessageID, sendErr.Error(), now)
			if markErr == nil {
				log.Error("outbox message failed permanently", "attempts", n, "error", sendErr)
			}
		} else {
			next := now.Add(Backoff(n, r.cfg.BackoffBase, r.cfg.BackoffMax, r.rnd))
			markErr = r.store.MarkRetry(markCtx, m.MessageID, next, sendErr.Error(), now)
			if markErr == nil {
				log.Warn("outbox delivery failed; will retry", "next_retry_at", next, "error", sendErr)
			}
		}
	}
	if markErr != nil {
		if errors.Is(markErr, ports.ErrNotFound) {
			log.Warn("outbox lease lost before mark; ignoring", "error", markErr)
			return
		}
		log.Error("outbox mark failed", "error", markErr)
	}
}

// Run polls until ctx is done, then returns nil. When a batch comes back full it
// processes the next batch immediately instead of waiting for the poll interval.
func (r *Relay) Run(ctx context.Context) error {
	r.log.Info("outbox relay started", "poll_interval", r.cfg.PollInterval.String(), "batch_size", r.cfg.BatchSize,
		"concurrency", r.cfg.Concurrency, "lease", r.cfg.LeaseDuration.String())
	defer r.log.Info("outbox relay stopped")
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-timer.C:
		}
		for {
			n, err := r.ProcessOnce(ctx)
			if err != nil {
				if ctx.Err() != nil {
					return nil
				}
				r.log.Error("outbox claim failed", "error", err)
				break
			}
			if n < r.cfg.BatchSize || ctx.Err() != nil {
				break
			}
		}
		timer.Reset(r.cfg.PollInterval)
	}
}
