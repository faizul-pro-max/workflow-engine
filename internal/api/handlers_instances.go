package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/faizulg/workflow-engine/internal/domain"
	"github.com/faizulg/workflow-engine/internal/engine"
	"github.com/faizulg/workflow-engine/internal/rules"
)

type itemsResponse[T any] struct {
	Items []T `json:"items"`
}

func items[T any](xs []T) itemsResponse[T] {
	if xs == nil {
		xs = []T{}
	}
	return itemsResponse[T]{Items: xs}
}

func asCompileError(err error) (*rules.CompileError, bool) {
	var ce *rules.CompileError
	if errors.As(err, &ce) {
		return ce, true
	}
	return nil, false
}

func (s *server) createInstance(w http.ResponseWriter, r *http.Request) {
	var req engine.CreateInstanceRequest
	if err := decodeJSON(r, &req); err != nil {
		s.writeError(w, r, err)
		return
	}
	req.TenantID = tenantFrom(r.Context())
	inst, err := s.svc.CreateInstance(r.Context(), req)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	w.Header().Set("Location", "/v1/instances/"+inst.InstanceID)
	writeJSON(w, http.StatusCreated, inst)
}

func (s *server) listInstances(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	entityType, entityID := strings.TrimSpace(q.Get("entity_type")), strings.TrimSpace(q.Get("entity_id"))
	if entityType == "" || entityID == "" {
		s.writeError(w, r, badRequest("query parameters entity_type and entity_id are required"))
		return
	}
	list, err := s.svc.ListInstancesByEntity(r.Context(), tenantFrom(r.Context()), entityType, entityID)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, items(list))
}

func (s *server) getInstance(w http.ResponseWriter, r *http.Request) {
	inst, err := s.svc.GetInstance(r.Context(), tenantFrom(r.Context()), r.PathValue("instance_id"))
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, inst)
}

// parseRoles accepts comma-separated and/or repeated values: roles=a,b&roles=c => [a b c].
func parseRoles(values []string) []string {
	out := []string{}
	for _, v := range values {
		for _, part := range strings.Split(v, ",") {
			if part = strings.TrimSpace(part); part != "" {
				out = append(out, part)
			}
		}
	}
	return out
}

func (s *server) availableTransitionsGET(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	req := engine.AvailableTransitionsRequest{
		TenantID:   tenantFrom(r.Context()),
		InstanceID: r.PathValue("instance_id"),
		Actor:      engine.Actor{ID: strings.TrimSpace(q.Get("actor_id")), Roles: parseRoles(q["roles"])},
	}
	s.availableTransitions(w, r, req)
}

func (s *server) availableTransitionsPOST(w http.ResponseWriter, r *http.Request) {
	var req engine.AvailableTransitionsRequest
	if err := decodeJSON(r, &req); err != nil {
		s.writeError(w, r, err)
		return
	}
	req.TenantID = tenantFrom(r.Context())
	req.InstanceID = r.PathValue("instance_id")
	if req.Actor.Roles == nil {
		req.Actor.Roles = []string{}
	}
	s.availableTransitions(w, r, req)
}

func (s *server) availableTransitions(w http.ResponseWriter, r *http.Request, req engine.AvailableTransitionsRequest) {
	res, err := s.svc.AvailableTransitions(r.Context(), req)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	if res.Items == nil {
		res.Items = []engine.AvailableTransition{}
	}
	for i := range res.Items {
		if res.Items[i].AllowedDecisions == nil {
			res.Items[i].AllowedDecisions = []domain.VoteDecision{}
		}
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *server) executeTransition(w http.ResponseWriter, r *http.Request) {
	var req engine.ExecuteTransitionRequest
	if err := decodeJSON(r, &req); err != nil {
		s.writeError(w, r, err)
		return
	}
	req.TenantID = tenantFrom(r.Context())
	req.InstanceID = r.PathValue("instance_id")
	req.TransitionID = r.PathValue("transition_id")
	if req.Actor.Roles == nil {
		req.Actor.Roles = []string{}
	}
	res, err := s.svc.ExecuteTransition(r.Context(), req)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *server) auditTrail(w http.ResponseWriter, r *http.Request) {
	trail, err := s.svc.GetAuditTrail(r.Context(), tenantFrom(r.Context()), r.PathValue("instance_id"))
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, items(trail))
}
