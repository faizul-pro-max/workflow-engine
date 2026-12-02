package engine

import (
	"context"
	"io"
	"log/slog"
	"time"

	"github.com/faizulg/workflow-engine/internal/domain"
	"github.com/faizulg/workflow-engine/internal/ids"
	"github.com/faizulg/workflow-engine/internal/ports"
	"github.com/faizulg/workflow-engine/internal/rules"
)

const (
	defaultMaxRetries     = 5
	defaultRetryBaseDelay = 5 * time.Millisecond
	// maxBackoffShift caps the exponential part of the backoff so large MaxRetries values
	// cannot overflow or produce absurd sleeps.
	maxBackoffShift = 8
	// publishRetries is the number of extra attempts PublishVersion makes when a concurrent
	// publish grabbed the same version number.
	publishRetries = 3
)

// Engine implements Service.
type Engine struct {
	store ports.WorkflowStore
	eval  rules.Evaluator
	opts  Options
	log   *slog.Logger
}

var _ Service = (*Engine)(nil)

// New builds an Engine, applying defaults for every zero-valued option.
func New(store ports.WorkflowStore, eval rules.Evaluator, opts Options) *Engine {
	if opts.Clock == nil {
		opts.Clock = time.Now
	}
	if opts.NewID == nil {
		opts.NewID = ids.New
	}
	if opts.MaxRetries <= 0 {
		opts.MaxRetries = defaultMaxRetries
	}
	if opts.RetryBaseDelay <= 0 {
		opts.RetryBaseDelay = defaultRetryBaseDelay
	}
	if opts.OutboxMaxAttempts <= 0 {
		opts.OutboxMaxAttempts = domain.DefaultOutboxMaxAttempts
	}
	if opts.Logger == nil {
		opts.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &Engine{store: store, eval: eval, opts: opts, log: opts.Logger}
}

// now returns the engine clock in UTC truncated to milliseconds (Mongo precision).
func (e *Engine) now() time.Time {
	return e.opts.Clock().UTC().Truncate(time.Millisecond)
}

// visible implements the tenant visibility rule: an empty caller tenant sees everything,
// otherwise the resource tenant must match exactly.
func visible(callerTenant, resourceTenant string) bool {
	return callerTenant == "" || callerTenant == resourceTenant
}

// checkTenant returns ports.ErrNotFound when the resource is not visible to the caller.
func checkTenant(callerTenant, resourceTenant string) error {
	if !visible(callerTenant, resourceTenant) {
		return ports.ErrNotFound
	}
	return nil
}

// loadInstance fetches an instance and applies the tenant check.
func (e *Engine) loadInstance(ctx context.Context, tenantID, instanceID string) (domain.WorkflowInstance, error) {
	inst, err := e.store.GetInstance(ctx, instanceID)
	if err != nil {
		return domain.WorkflowInstance{}, err
	}
	if err := checkTenant(tenantID, inst.TenantID); err != nil {
		return domain.WorkflowInstance{}, err
	}
	return inst, nil
}
