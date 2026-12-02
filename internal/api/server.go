// Package api exposes engine.Service over the REST contract of PLAN §2.10.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"

	"github.com/faizulg/workflow-engine/internal/engine"
)

// DefaultMaxBodyBytes is the request body limit (1 MiB).
const DefaultMaxBodyBytes int64 = 1 << 20

// Options configures the HTTP handler.
type Options struct {
	APIToken           string                          // non-empty: require "Authorization: Bearer <token>" on /v1/*
	RequireTenant      bool                            // X-Tenant-ID mandatory on /v1/*
	CORSAllowedOrigins []string                        // "*" allows any origin
	Ready              func(ctx context.Context) error // readiness probe (store.Ping); nil => always ready
	Logger             *slog.Logger                    // nil => slog.Default()
	MaxBodyBytes       int64                           // <= 0 => DefaultMaxBodyBytes
}

type server struct {
	svc         engine.Service
	opts        Options
	log         *slog.Logger
	corsAny     bool
	corsOrigins map[string]struct{}
}

// NewServer builds the full handler chain:
// recover -> request log -> CORS -> auth (/v1/) -> tenant (/v1/) -> body limit -> routes.
func NewServer(svc engine.Service, opts Options) http.Handler {
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.MaxBodyBytes <= 0 {
		opts.MaxBodyBytes = DefaultMaxBodyBytes
	}
	s := &server{svc: svc, opts: opts, log: opts.Logger, corsOrigins: map[string]struct{}{}}
	for _, o := range opts.CORSAllowedOrigins {
		if o == "*" {
			s.corsAny = true
		}
		s.corsOrigins[o] = struct{}{}
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.healthz)
	mux.HandleFunc("GET /readyz", s.readyz)

	mux.HandleFunc("POST /v1/workflows", s.createWorkflow)
	mux.HandleFunc("POST /v1/workflows/validate", s.validateWorkflow)
	mux.HandleFunc("POST /v1/workflows/{workflow_id}/versions", s.publishVersion)
	mux.HandleFunc("GET /v1/workflows/{workflow_id}", s.getLatestWorkflow)
	mux.HandleFunc("GET /v1/workflows/{workflow_id}/versions/{version}", s.getWorkflowVersion)
	mux.HandleFunc("POST /v1/cel/validate", s.validateCEL)

	mux.HandleFunc("POST /v1/instances", s.createInstance)
	mux.HandleFunc("GET /v1/instances", s.listInstances)
	mux.HandleFunc("GET /v1/instances/{instance_id}", s.getInstance)
	mux.HandleFunc("GET /v1/instances/{instance_id}/available-transitions", s.availableTransitionsGET)
	mux.HandleFunc("POST /v1/instances/{instance_id}/available-transitions", s.availableTransitionsPOST)
	mux.HandleFunc("POST /v1/instances/{instance_id}/transitions/{transition_id}", s.executeTransition)
	mux.HandleFunc("GET /v1/instances/{instance_id}/audit", s.auditTrail)

	// JSON 404 for everything else (also covers wrong methods, which ServeMux would answer 405 in plain text).
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusNotFound, ErrorBody{Error: ErrorDetail{Code: CodeNotFound, Message: "route not found"}})
	})

	var h http.Handler = mux
	h = s.bodyLimitMW(h)
	h = s.tenantMW(h)
	h = s.authMW(h)
	h = s.corsMW(h)
	h = s.logMW(h)
	h = s.recoverMW(h)
	return h
}

func (s *server) healthz(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *server) readyz(w http.ResponseWriter, r *http.Request) {
	if s.opts.Ready != nil {
		if err := s.opts.Ready(r.Context()); err != nil {
			s.log.WarnContext(r.Context(), "readiness check failed", "error", err)
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "unavailable"})
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// decodeJSON decodes exactly one JSON value; unknown fields are ignored.
func decodeJSON(r *http.Request, v any) error {
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(v); err != nil {
		var mbe *http.MaxBytesError
		switch {
		case errors.As(err, &mbe):
			return badRequest("request body exceeds %d bytes", mbe.Limit)
		case errors.Is(err, io.EOF):
			return badRequest("request body is empty")
		default:
			return badRequest("malformed JSON: %v", err)
		}
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			return badRequest("request body exceeds %d bytes", mbe.Limit)
		}
		return badRequest("request body must contain a single JSON value")
	}
	return nil
}
