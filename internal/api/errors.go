package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/faizulg/workflow-engine/internal/definition"
	"github.com/faizulg/workflow-engine/internal/engine"
	"github.com/faizulg/workflow-engine/internal/ports"
	"github.com/faizulg/workflow-engine/internal/rules"
)

// Error codes of the REST contract (PLAN §2.10).
const (
	CodeInvalidRequest       = "INVALID_REQUEST"
	CodeInvalidDefinition    = "INVALID_DEFINITION"
	CodeInvalidExpression    = "INVALID_EXPRESSION"
	CodeUnauthorized         = "UNAUTHORIZED"
	CodeForbidden            = "FORBIDDEN"
	CodeNotFound             = "NOT_FOUND"
	CodeVersionConflict      = "VERSION_CONFLICT"
	CodeAlreadyExists        = "ALREADY_EXISTS"
	CodeGuardEvaluationError = "GUARD_EVALUATION_ERROR"
	CodeGuardFailed          = "GUARD_FAILED"
	CodeDuplicateVote        = "DUPLICATE_VOTE"
	CodeInvalidState         = "INVALID_STATE"
	CodeInternal             = "INTERNAL"
)

// errUnauthorized is raised by the auth middleware.
var errUnauthorized = errors.New("missing or invalid bearer token")

// badRequest wraps engine.ErrInvalidRequest so it maps to 400 INVALID_REQUEST.
func badRequest(format string, a ...any) error {
	return fmt.Errorf("%w: %s", engine.ErrInvalidRequest, fmt.Sprintf(format, a...))
}

// ErrorBody is the JSON shape of every non-2xx response.
type ErrorBody struct {
	Error ErrorDetail `json:"error"`
}

type ErrorDetail struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Details any    `json:"details,omitempty"`
}

type mapping struct {
	target error
	status int
	code   string
}

// errorTable is checked in order (PLAN §2.10).
var errorTable = []mapping{
	{engine.ErrInvalidRequest, http.StatusBadRequest, CodeInvalidRequest},
	{definition.ErrInvalidDefinition, http.StatusBadRequest, CodeInvalidDefinition},
	{rules.ErrCompile, http.StatusBadRequest, CodeInvalidExpression},
	{errUnauthorized, http.StatusUnauthorized, CodeUnauthorized},
	{ports.ErrForbidden, http.StatusForbidden, CodeForbidden},
	{ports.ErrNotFound, http.StatusNotFound, CodeNotFound},
	{ports.ErrVersionConflict, http.StatusConflict, CodeVersionConflict},
	{ports.ErrAlreadyExists, http.StatusConflict, CodeAlreadyExists},
	{rules.ErrEvaluation, http.StatusUnprocessableEntity, CodeGuardEvaluationError},
	{ports.ErrGuardFailed, http.StatusUnprocessableEntity, CodeGuardFailed},
	{ports.ErrDuplicateVote, http.StatusUnprocessableEntity, CodeDuplicateVote},
	{ports.ErrInvalidState, http.StatusUnprocessableEntity, CodeInvalidState},
}

// mapError returns the HTTP status and body for err.
func mapError(err error) (int, ErrorBody) {
	for _, m := range errorTable {
		if !errors.Is(err, m.target) {
			continue
		}
		body := ErrorBody{Error: ErrorDetail{Code: m.code, Message: err.Error()}}
		switch m.code {
		case CodeInvalidDefinition:
			var ve *definition.ValidationError
			if errors.As(err, &ve) {
				issues := ve.Issues
				if issues == nil {
					issues = []definition.Issue{}
				}
				body.Error.Details = issues
			}
		case CodeInvalidExpression:
			var ce *rules.CompileError
			if errors.As(err, &ce) {
				issues := ce.Issues
				if issues == nil {
					issues = []rules.Issue{}
				}
				body.Error.Details = issues
			}
		}
		return m.status, body
	}
	return http.StatusInternalServerError, ErrorBody{Error: ErrorDetail{Code: CodeInternal, Message: "internal server error"}}
}

func (s *server) writeError(w http.ResponseWriter, r *http.Request, err error) {
	status, body := mapError(err)
	if status == http.StatusInternalServerError {
		s.log.ErrorContext(r.Context(), "request failed", "method", r.Method, "path", r.URL.Path, "error", err)
	} else {
		s.log.DebugContext(r.Context(), "request rejected", "status", status, "code", body.Error.Code, "error", err)
	}
	writeJSON(w, status, body)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		slog.Error("encode response", "error", err)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":{"code":"INTERNAL","message":"internal server error"}}`))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(append(b, '\n'))
}
