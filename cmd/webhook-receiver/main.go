// Command webhook-receiver is a small host-application simulator for the workflow engine's
// outbox relay. It verifies X-Signature-256 (HMAC-SHA256 over the raw body) with
// outbox.Verify, dedupes deliveries by X-Event-ID, logs every event and exposes what it has
// received on GET /events for demos and tests.
//
// Environment:
//
//	ADDR            listen address (default ":9090")
//	WEBHOOK_SECRET  shared HMAC secret (required; must equal the server's WEBHOOK_SECRET)
//	FAIL_FIRST_N    answer the first N deliveries of every new event id with HTTP 500 (default 0),
//	                to demonstrate the relay's retry/backoff
//
// Endpoints:
//
//	POST /<any path>  webhook delivery (point the server's WEBHOOK_URL here, e.g. http://localhost:9090/webhook)
//	GET  /events      {"items":[...], "stats":{...}}; optional ?instance_id= and ?event_type= filters
//	GET  /healthz     {"status":"ok"}
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/faizulg/workflow-engine/internal/domain"
	"github.com/faizulg/workflow-engine/internal/outbox"
)

// maxBody bounds a webhook body (the engine's payloads are a few KiB).
const maxBody = 1 << 20

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := run(logger); err != nil {
		logger.Error("webhook receiver exited with error", "error", err)
		os.Exit(1)
	}
}

func run(logger *slog.Logger) error {
	addr := envOr("ADDR", ":9090")
	secret := os.Getenv("WEBHOOK_SECRET")
	if secret == "" {
		return errors.New("WEBHOOK_SECRET is required")
	}
	failFirstN := 0
	if v := os.Getenv("FAIL_FIRST_N"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return fmt.Errorf("FAIL_FIRST_N must be a non-negative integer, got %q", v)
		}
		failFirstN = n
	}

	rcv := newReceiver([]byte(secret), failFirstN, logger)
	srv := &http.Server{
		Addr:              addr,
		Handler:           rcv.routes(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	errc := make(chan error, 1)
	go func() {
		logger.Info("webhook receiver listening", "addr", addr, "fail_first_n", failFirstN)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errc <- err
		}
		close(errc)
	}()
	select {
	case <-ctx.Done():
		logger.Info("shutdown signal received")
	case err := <-errc:
		if err != nil {
			return err
		}
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// Event is one deduplicated, signature-verified delivery as listed by GET /events.
type Event struct {
	EventID         string                `json:"event_id"`
	EventType       string                `json:"event_type"`
	InstanceID      string                `json:"instance_id"`
	WorkflowID      string                `json:"workflow_id"`
	WorkflowVersion int                   `json:"workflow_version"`
	InstanceVersion int64                 `json:"instance_version"`
	TransitionID    string                `json:"transition_id,omitempty"`
	FromState       string                `json:"from_state,omitempty"`
	ToState         string                `json:"to_state,omitempty"`
	CurrentState    string                `json:"current_state"`
	Status          domain.InstanceStatus `json:"status"`
	ActorID         string                `json:"actor_id"`
	Deliveries      int                   `json:"deliveries"` // every verified attempt, including injected failures and duplicates
	ReceivedAt      time.Time             `json:"received_at"`
	Payload         json.RawMessage       `json:"payload"`
}

// Stats summarises receiver activity.
type Stats struct {
	Accepted          int `json:"accepted"`
	Duplicates        int `json:"duplicates"`
	InvalidSignatures int `json:"invalid_signatures"`
	InjectedFailures  int `json:"injected_failures"`
	BadRequests       int `json:"bad_requests"`
}

type receiver struct {
	secret     []byte
	failFirstN int
	log        *slog.Logger
	now        func() time.Time

	mu       sync.Mutex
	attempts map[string]int    // verified delivery attempts per event id
	byID     map[string]*Event // accepted (deduped) events
	order    []string          // acceptance order
	stats    Stats
}

func newReceiver(secret []byte, failFirstN int, logger *slog.Logger) *receiver {
	if logger == nil {
		logger = slog.Default()
	}
	return &receiver{
		secret:     secret,
		failFirstN: failFirstN,
		log:        logger,
		now:        time.Now,
		attempts:   map[string]int{},
		byID:       map[string]*Event{},
	}
}

func (r *receiver) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /events", r.listEvents)
	mux.HandleFunc("POST /", r.webhook)
	return mux
}

func (r *receiver) webhook(w http.ResponseWriter, req *http.Request) {
	body, err := io.ReadAll(io.LimitReader(req.Body, maxBody+1))
	if err != nil || len(body) > maxBody {
		r.badRequest(w, "unreadable or oversized body")
		return
	}
	// Verify the signature over the exact raw bytes before parsing anything.
	if !outbox.Verify(r.secret, body, req.Header.Get("X-Signature-256")) {
		r.mu.Lock()
		r.stats.InvalidSignatures++
		r.mu.Unlock()
		r.log.Warn("rejected webhook: invalid signature", "event_id", req.Header.Get("X-Event-ID"))
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid signature"})
		return
	}
	eventID := req.Header.Get("X-Event-ID")
	if eventID == "" {
		r.badRequest(w, "missing X-Event-ID")
		return
	}
	var p domain.EventPayload
	if err := json.Unmarshal(body, &p); err != nil {
		r.badRequest(w, "body is not an EventPayload")
		return
	}
	if p.EventID != eventID {
		r.badRequest(w, "payload event_id does not match X-Event-ID")
		return
	}

	r.mu.Lock()
	r.attempts[eventID]++
	attempt := r.attempts[eventID]
	if ev, seen := r.byID[eventID]; seen {
		ev.Deliveries = attempt
		r.stats.Duplicates++
		r.mu.Unlock()
		r.log.Info("duplicate webhook ignored", "event_id", eventID, "event_type", p.EventType, "deliveries", attempt)
		writeJSON(w, http.StatusOK, map[string]string{"status": "duplicate"})
		return
	}
	if attempt <= r.failFirstN {
		r.stats.InjectedFailures++
		r.mu.Unlock()
		r.log.Info("injected failure", "event_id", eventID, "event_type", p.EventType, "attempt", attempt)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "injected failure"})
		return
	}
	ev := &Event{
		EventID:         eventID,
		EventType:       p.EventType,
		InstanceID:      p.Instance.InstanceID,
		WorkflowID:      p.Instance.WorkflowID,
		WorkflowVersion: p.Instance.WorkflowVersion,
		InstanceVersion: p.Instance.Version,
		CurrentState:    p.Instance.CurrentState,
		Status:          p.Instance.Status,
		ActorID:         p.Actor.ID,
		Deliveries:      attempt,
		ReceivedAt:      r.now().UTC(),
		Payload:         json.RawMessage(body),
	}
	if p.Transition != nil {
		ev.TransitionID, ev.FromState, ev.ToState = p.Transition.ID, p.Transition.From, p.Transition.To
	}
	r.byID[eventID] = ev
	r.order = append(r.order, eventID)
	r.stats.Accepted++
	r.mu.Unlock()

	r.log.Info("webhook received",
		"event_id", eventID, "event_type", p.EventType, "instance_id", p.Instance.InstanceID,
		"instance_version", p.Instance.Version, "state", p.Instance.CurrentState, "status", p.Instance.Status,
		"transition", ev.TransitionID, "actor", p.Actor.ID, "attempt", attempt)
	writeJSON(w, http.StatusOK, map[string]string{"status": "accepted"})
}

func (r *receiver) badRequest(w http.ResponseWriter, msg string) {
	r.mu.Lock()
	r.stats.BadRequests++
	r.mu.Unlock()
	r.log.Warn("rejected webhook", "reason", msg)
	writeJSON(w, http.StatusBadRequest, map[string]string{"error": msg})
}

func (r *receiver) listEvents(w http.ResponseWriter, req *http.Request) {
	instanceID := req.URL.Query().Get("instance_id")
	eventType := req.URL.Query().Get("event_type")
	r.mu.Lock()
	items := make([]Event, 0, len(r.order))
	for _, id := range r.order {
		ev := r.byID[id]
		if (instanceID == "" || ev.InstanceID == instanceID) && (eventType == "" || ev.EventType == eventType) {
			items = append(items, *ev)
		}
	}
	stats := r.stats
	r.mu.Unlock()
	writeJSON(w, http.StatusOK, struct {
		Items []Event `json:"items"`
		Stats Stats   `json:"stats"`
	}{items, stats})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
