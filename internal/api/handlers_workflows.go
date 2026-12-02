package api

import (
	"fmt"
	"net/http"
	"strconv"

	"github.com/faizulg/workflow-engine/internal/definition"
	"github.com/faizulg/workflow-engine/internal/domain"
	"github.com/faizulg/workflow-engine/internal/rules"
)

// checkBodyTenant enforces "tenant_id must be empty or equal to the header".
func checkBodyTenant(def domain.WorkflowDefinition, tenant string) error {
	if def.TenantID != "" && def.TenantID != tenant {
		return badRequest("tenant_id %q does not match the %s header", def.TenantID, TenantHeader)
	}
	return nil
}

func workflowLocation(def domain.WorkflowDefinition) string {
	return fmt.Sprintf("/v1/workflows/%s/versions/%d", def.WorkflowID, def.Version)
}

func (s *server) createWorkflow(w http.ResponseWriter, r *http.Request) {
	var def domain.WorkflowDefinition
	if err := decodeJSON(r, &def); err != nil {
		s.writeError(w, r, err)
		return
	}
	tenant := tenantFrom(r.Context())
	if err := checkBodyTenant(def, tenant); err != nil {
		s.writeError(w, r, err)
		return
	}
	out, err := s.svc.CreateWorkflow(r.Context(), tenant, def)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	w.Header().Set("Location", workflowLocation(out))
	writeJSON(w, http.StatusCreated, out)
}

func (s *server) publishVersion(w http.ResponseWriter, r *http.Request) {
	workflowID := r.PathValue("workflow_id")
	var def domain.WorkflowDefinition
	if err := decodeJSON(r, &def); err != nil {
		s.writeError(w, r, err)
		return
	}
	if def.WorkflowID != "" && def.WorkflowID != workflowID {
		s.writeError(w, r, badRequest("body workflow_id %q does not match path %q", def.WorkflowID, workflowID))
		return
	}
	def.WorkflowID = workflowID
	tenant := tenantFrom(r.Context())
	if err := checkBodyTenant(def, tenant); err != nil {
		s.writeError(w, r, err)
		return
	}
	out, err := s.svc.PublishVersion(r.Context(), tenant, workflowID, def)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	w.Header().Set("Location", workflowLocation(out))
	writeJSON(w, http.StatusCreated, out)
}

func (s *server) getLatestWorkflow(w http.ResponseWriter, r *http.Request) {
	def, err := s.svc.GetDefinition(r.Context(), tenantFrom(r.Context()), r.PathValue("workflow_id"), 0)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, def)
}

func (s *server) getWorkflowVersion(w http.ResponseWriter, r *http.Request) {
	raw := r.PathValue("version")
	version, err := strconv.Atoi(raw)
	if err != nil || version < 1 {
		s.writeError(w, r, badRequest("version %q must be a positive integer", raw))
		return
	}
	def, err := s.svc.GetDefinition(r.Context(), tenantFrom(r.Context()), r.PathValue("workflow_id"), version)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, def)
}

type validateDefinitionResponse struct {
	Valid  bool               `json:"valid"`
	Issues []definition.Issue `json:"issues"`
}

func (s *server) validateWorkflow(w http.ResponseWriter, r *http.Request) {
	var def domain.WorkflowDefinition
	if err := decodeJSON(r, &def); err != nil {
		s.writeError(w, r, err)
		return
	}
	res := s.svc.ValidateDefinition(r.Context(), def)
	issues := res.Issues
	if issues == nil {
		issues = []definition.Issue{}
	}
	writeJSON(w, http.StatusOK, validateDefinitionResponse{Valid: res.Valid(), Issues: issues})
}

type celValidateRequest struct {
	Expression string `json:"expression"`
}

type celValidateResponse struct {
	Valid  bool          `json:"valid"`
	Issues []rules.Issue `json:"issues"`
}

func (s *server) validateCEL(w http.ResponseWriter, r *http.Request) {
	var req celValidateRequest
	if err := decodeJSON(r, &req); err != nil {
		s.writeError(w, r, err)
		return
	}
	err := s.svc.ValidateExpression(r.Context(), req.Expression)
	if err == nil {
		writeJSON(w, http.StatusOK, celValidateResponse{Valid: true, Issues: []rules.Issue{}})
		return
	}
	if ce, ok := asCompileError(err); ok {
		issues := ce.Issues
		if len(issues) == 0 {
			issues = []rules.Issue{{Message: ce.Error()}}
		}
		writeJSON(w, http.StatusOK, celValidateResponse{Valid: false, Issues: issues})
		return
	}
	s.writeError(w, r, err)
}
