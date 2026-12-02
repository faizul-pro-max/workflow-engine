//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/faizulg/workflow-engine/internal/definition"
	"github.com/faizulg/workflow-engine/internal/domain"
	"github.com/faizulg/workflow-engine/internal/engine"
	"github.com/faizulg/workflow-engine/internal/outbox"
)

// ---- actors and fixtures ----

var (
	// The maker also holds the checker role, so only prevent_self_approval stops self sign-off.
	maker = engine.Actor{ID: "usr_maker", Roles: []string{"agent_maker", "compliance_checker"}}
	ops   = engine.Actor{ID: "usr_ops", Roles: []string{"ops_viewer"}}
)

func checker(i int) engine.Actor {
	return engine.Actor{ID: fmt.Sprintf("checker_%d", i), Roles: []string{"compliance_checker"}}
}

const (
	trSubmit  = "tr_submit_review"
	trApprove = "tr_approve"
)

// customsDef loads examples/customs_clearance.json under a different workflow id.
func customsDef(t *testing.T, workflowID string) domain.WorkflowDefinition {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(repoRoot, "examples", "customs_clearance.json"))
	require.NoError(t, err)
	var def domain.WorkflowDefinition
	require.NoError(t, json.Unmarshal(raw, &def))
	def.WorkflowID = workflowID
	return def
}

// strictCustoms is "v2": submit also needs a certificate of origin, sign-off needs 3 approvals.
func strictCustoms(def domain.WorkflowDefinition) domain.WorkflowDefinition {
	for i := range def.Transitions {
		switch def.Transitions[i].ID {
		case trSubmit:
			def.Transitions[i].GuardExpression += " && doc.has_coo == true"
		case trApprove:
			def.Transitions[i].ApprovalConfig.MinApprovals = 3
		}
	}
	return def
}

// shipmentCtx sends every key any customs guard reads (a missing key is a CEL evaluation error,
// not false; see "technical details.md", WP1/WP2).
func shipmentCtx(hasInvoice, hasBOL, hasCOO bool, amount float64) map[string]any {
	return map[string]any{
		"doc":     map[string]any{"has_invoice": hasInvoice, "has_bol": hasBOL, "has_coo": hasCOO, "hs_verified": false},
		"invoice": map[string]any{"amount": amount},
	}
}

// sendBackDef is a review loop: review can be sent back to draft, which re-opens the approval
// round on resubmission. tr_release also emits a post-action event with a custom target.
func sendBackDef(workflowID string) domain.WorkflowDefinition {
	return domain.WorkflowDefinition{
		WorkflowID:   workflowID,
		Name:         "Release with send-back",
		InitialState: "draft",
		States: []domain.StateSpec{
			{ID: "draft", Label: "Draft", Type: domain.StateInitial},
			{ID: "review", Label: "In Review", Type: domain.StateIntermediate},
			{ID: "released", Label: "Released", Type: domain.StateFinal},
		},
		Transitions: []domain.TransitionSpec{
			{ID: "tr_submit", Name: "Submit", From: "draft", To: "review", AllowedRoles: []string{"agent_maker"}},
			{
				ID: "tr_release", Name: "Release", From: "review", To: "released", AllowedRoles: []string{"compliance_checker"},
				ApprovalConfig: domain.ApprovalConfig{Required: true, Strategy: domain.ApprovalQuorum, MinApprovals: 2, PreventSelfApproval: true},
				PostActions:    []domain.PostActionSpec{{Type: domain.PostActionEvent, Target: "shipment.released"}},
			},
			{ID: "tr_send_back", Name: "Send back", From: "review", To: "draft", AllowedRoles: []string{"compliance_checker"}},
		},
	}
}

// ---- suite ----

type suite struct {
	driver string
	c      *client
	rcv    *testReceiver
	srv    *process
}

func TestE2E(t *testing.T) {
	for _, d := range drivers() {
		t.Run(d, func(t *testing.T) { runSuite(t, d) })
	}
}

func runSuite(t *testing.T, driver string) {
	rcv := newTestReceiver(t) // closed last: the server (registered later) stops first
	env := serverEnv(driverEnv(t, driver), rcv.URL())
	srv := startProcess(t, "server-"+driver, serverBin, "HTTP_ADDR", "/readyz", env)
	s := &suite{driver: driver, c: newClient(srv.base, apiToken), rcv: rcv, srv: srv}

	steps := []struct {
		name string
		fn   func(*testing.T)
	}{
		{"auth_token", s.authToken},
		{"publish_and_versions", s.publishAndVersions},
		{"cel_validate", s.celValidate},
		{"customs_happy_path", s.customsHappyPath},
		{"reject_path", s.rejectPath},
		{"version_pinning", s.versionPinning},
		{"round_reset_after_send_back", s.roundReset},
		{"available_transitions_per_actor", s.availableTransitions},
		{"concurrent_approvers", s.concurrentApprovers},
		{"tenant_isolation", s.tenantIsolation},
		{"webhook_retry_instance", s.webhookRetryInstance},
		{"webhook_delivery", s.webhookDelivery}, // last: reconciles every instance created above
	}
	for _, st := range steps {
		t.Run(st.name, st.fn)
	}
}

// 0. Bearer token on /v1/*, probes open.
func (s *suite) authToken(t *testing.T) {
	for _, auth := range []string{"", "Bearer wrong-token", "Basic " + apiToken, apiToken} {
		r := s.c.do(t, http.MethodGet, "/v1/workflows/wf_customs", nil, withAuth(auth))
		expectError(t, r, http.StatusUnauthorized, "UNAUTHORIZED")
		require.Contains(t, r.Header.Get("WWW-Authenticate"), "Bearer")
	}
	expectError(t, s.c.do(t, http.MethodPost, "/v1/cel/validate", map[string]string{"expression": "true"}, withAuth("")),
		http.StatusUnauthorized, "UNAUTHORIZED")
	for _, p := range []string{"/healthz", "/readyz"} {
		var body map[string]string
		expect(t, s.c.do(t, http.MethodGet, p, nil, withAuth("")), http.StatusOK, &body)
		require.Equal(t, "ok", body["status"])
	}
	// The right token passes auth (and reaches a JSON 404 for an unknown workflow).
	expectError(t, s.c.do(t, http.MethodGet, "/v1/workflows/wf_absent", nil), http.StatusNotFound, "NOT_FOUND")
}

// 1. Publish, versions, duplicates, invalid definitions.
func (s *suite) publishAndVersions(t *testing.T) {
	v1 := s.c.createWorkflow(t, customsDef(t, "wf_customs"))
	require.Equal(t, "Customs Clearance", v1.Name)
	require.Len(t, v1.Transitions, 2)
	require.False(t, v1.CreatedAt.IsZero())

	expectError(t, s.c.do(t, http.MethodPost, "/v1/workflows", customsDef(t, "wf_customs")), http.StatusConflict, "ALREADY_EXISTS")

	v2 := s.c.publishVersion(t, strictCustoms(customsDef(t, "wf_customs")))
	require.Equal(t, 2, v2.Version)

	var latest domain.WorkflowDefinition
	expect(t, s.c.do(t, http.MethodGet, "/v1/workflows/wf_customs", nil), http.StatusOK, &latest)
	require.Equal(t, 2, latest.Version)
	require.Contains(t, latest.Transitions[0].GuardExpression, "has_coo")

	var first domain.WorkflowDefinition
	expect(t, s.c.do(t, http.MethodGet, "/v1/workflows/wf_customs/versions/1", nil), http.StatusOK, &first)
	require.Equal(t, 1, first.Version)
	require.Equal(t, "doc.has_invoice == true && doc.has_bol == true", first.Transitions[0].GuardExpression)
	require.Equal(t, "rejected", first.Transitions[1].ApprovalConfig.RejectState)

	expectError(t, s.c.do(t, http.MethodGet, "/v1/workflows/wf_customs/versions/99", nil), http.StatusNotFound, "NOT_FOUND")
	expectError(t, s.c.do(t, http.MethodPost, "/v1/workflows/wf_nope/versions", customsDef(t, "wf_nope")), http.StatusNotFound, "NOT_FOUND")
	expectError(t, s.c.do(t, http.MethodPost, "/v1/workflows/wf_customs/versions", customsDef(t, "wf_other")), http.StatusBadRequest, "INVALID_REQUEST")

	// Invalid: dangling `to` and a CEL compile error.
	bad := customsDef(t, "wf_bad")
	bad.Transitions[0].To = "nowhere"
	bad.Transitions[1].GuardExpression = "invoice.amount <="
	e := expectError(t, s.c.do(t, http.MethodPost, "/v1/workflows", bad), http.StatusBadRequest, "INVALID_DEFINITION")
	codes := map[string]string{}
	for _, raw := range e.Error.Details {
		var iss definition.Issue
		require.NoError(t, json.Unmarshal(raw, &iss))
		codes[iss.Code] = iss.Path
	}
	require.Equal(t, "transitions[0].to", codes[definition.CodeUnknownToState], "details: %v", codes)
	require.Equal(t, "transitions[1].guard_expression", codes[definition.CodeCELCompileError], "details: %v", codes)
	expectError(t, s.c.do(t, http.MethodGet, "/v1/workflows/wf_bad", nil), http.StatusNotFound, "NOT_FOUND") // not persisted

	// /validate never persists and always answers 200.
	var vr struct {
		Valid  bool               `json:"valid"`
		Issues []definition.Issue `json:"issues"`
	}
	expect(t, s.c.do(t, http.MethodPost, "/v1/workflows/validate", bad), http.StatusOK, &vr)
	require.False(t, vr.Valid)
	require.NotEmpty(t, vr.Issues)
	expect(t, s.c.do(t, http.MethodPost, "/v1/workflows/validate", customsDef(t, "wf_valid")), http.StatusOK, &vr)
	require.True(t, vr.Valid, "issues: %+v", vr.Issues)

	expectError(t, s.c.do(t, http.MethodPost, "/v1/workflows", []byte(`{"workflow_id":`)), http.StatusBadRequest, "INVALID_REQUEST")
}

// 2. CEL validation endpoint.
func (s *suite) celValidate(t *testing.T) {
	type celResult struct {
		Valid  bool `json:"valid"`
		Issues []struct {
			Message string `json:"message"`
			Line    int    `json:"line"`
			Column  int    `json:"column"`
		} `json:"issues"`
	}
	var ok celResult
	r := s.c.do(t, http.MethodPost, "/v1/cel/validate", map[string]string{"expression": "doc.has_invoice == true && invoice.amount <= 100000"})
	expect(t, r, http.StatusOK, &ok)
	require.True(t, ok.Valid)
	require.Contains(t, string(r.Body), `"issues":[]`)

	var bad celResult
	expect(t, s.c.do(t, http.MethodPost, "/v1/cel/validate", map[string]string{"expression": "doc.has_invoice =="}), http.StatusOK, &bad)
	require.False(t, bad.Valid)
	require.NotEmpty(t, bad.Issues)
	require.NotEmpty(t, bad.Issues[0].Message)
	require.GreaterOrEqual(t, bad.Issues[0].Line, 1)
	require.GreaterOrEqual(t, bad.Issues[0].Column, 1)
}

// 3–5, 9, 12. The customs clearance happy path on v1 (pinned) while v2 is latest.
func (s *suite) customsHappyPath(t *testing.T) {
	entityID := "SHP-" + randHex(4)
	inst := s.c.createInstance(t, engine.CreateInstanceRequest{
		WorkflowID: "wf_customs", WorkflowVersion: 1, EntityType: "shipment", EntityID: entityID,
		CreatedBy: maker.ID, EntityContext: shipmentCtx(false, true, false, 5000),
	})
	require.Equal(t, 1, inst.WorkflowVersion)
	require.Equal(t, "draft", inst.CurrentState)
	require.Equal(t, domain.StatusActive, inst.Status)
	require.EqualValues(t, 1, inst.Version)
	require.EqualValues(t, 0, inst.StateSeq)

	// The guard is false (no invoice), so the maker sees nothing and cannot submit.
	require.Empty(t, s.c.available(t, inst.InstanceID, maker).Items)
	expectError(t, s.c.exec(t, inst.InstanceID, trSubmit, engine.ExecuteTransitionRequest{Actor: maker}), http.StatusUnprocessableEntity, "GUARD_FAILED")

	// Submit with the missing document (deep-merged into the stored context).
	res := s.c.execOK(t, inst.InstanceID, trSubmit, engine.ExecuteTransitionRequest{
		Actor: maker, EntityContext: map[string]any{"doc": map[string]any{"has_invoice": true}},
	}, engine.OutcomeTransitioned)
	require.Equal(t, "pending_check", res.Instance.CurrentState)
	require.Equal(t, domain.StatusActive, res.Instance.Status)
	require.EqualValues(t, 1, res.Instance.StateSeq)
	require.EqualValues(t, 2, res.Instance.Version)
	require.Equal(t, true, res.Instance.EntityContext["doc"].(map[string]any)["has_bol"], "deep merge keeps stored keys")

	// RBAC and self-approval.
	expectError(t, s.c.exec(t, inst.InstanceID, trApprove, engine.ExecuteTransitionRequest{Actor: maker, Decision: domain.VoteApprove}), http.StatusForbidden, "FORBIDDEN")
	expectError(t, s.c.exec(t, inst.InstanceID, trApprove, engine.ExecuteTransitionRequest{Actor: ops, Decision: domain.VoteApprove}), http.StatusForbidden, "FORBIDDEN")

	// First approval.
	const round = "pending_check:tr_approve:1:1"
	res = s.c.execOK(t, inst.InstanceID, trApprove, engine.ExecuteTransitionRequest{Actor: checker(1), Decision: domain.VoteApprove, Comment: "docs ok"}, engine.OutcomeVoteRecorded)
	require.Equal(t, domain.StatusPendingApproval, res.Instance.Status)
	require.NotNil(t, res.Approval)
	require.NotNil(t, res.Vote)
	require.Equal(t, round, res.Approval.RoundKey)
	require.Equal(t, domain.ApprovalQuorum, res.Approval.Strategy)
	require.Equal(t, 1, res.Approval.ApproveCount)
	require.Equal(t, 2, res.Approval.RequiredApprovals)
	require.Equal(t, 1, res.Approval.RemainingApprovals)
	require.Equal(t, round, res.Vote.RoundKey)

	// Duplicate vote.
	expectError(t, s.c.exec(t, inst.InstanceID, trApprove, engine.ExecuteTransitionRequest{Actor: checker(1), Decision: domain.VoteApprove}), http.StatusUnprocessableEntity, "DUPLICATE_VOTE")

	// Available transitions per actor.
	require.NotContains(t, ids(s.c.available(t, inst.InstanceID, checker(1)).Items), trApprove)
	av := s.c.available(t, inst.InstanceID, checker(2))
	require.Equal(t, "pending_check", av.CurrentState)
	require.Equal(t, domain.StatusPendingApproval, av.Status)
	item, ok := findAvailable(av.Items, trApprove)
	require.True(t, ok, "checker_2 must see tr_approve: %+v", av.Items)
	require.True(t, item.RequiresApproval)
	require.True(t, item.GuardPassed)
	require.Equal(t, []domain.VoteDecision{domain.VoteApprove, domain.VoteReject}, item.AllowedDecisions)
	require.Equal(t, "Cleared for Submission", item.ToLabel)
	require.Equal(t, 1, item.Approval.RemainingApprovals)

	// Second approval completes the instance.
	res = s.c.execOK(t, inst.InstanceID, trApprove, engine.ExecuteTransitionRequest{Actor: checker(2), Decision: domain.VoteApprove}, engine.OutcomeTransitioned)
	require.Equal(t, domain.StatusCompleted, res.Instance.Status)
	require.Equal(t, "approved", res.Instance.CurrentState)
	require.EqualValues(t, 2, res.Instance.StateSeq)
	require.Equal(t, 0, res.Approval.RemainingApprovals)

	// Terminal: everything else is INVALID_STATE, and nothing is available.
	expectError(t, s.c.exec(t, inst.InstanceID, trApprove, engine.ExecuteTransitionRequest{Actor: checker(3), Decision: domain.VoteApprove}), http.StatusUnprocessableEntity, "INVALID_STATE")
	expectError(t, s.c.exec(t, inst.InstanceID, trSubmit, engine.ExecuteTransitionRequest{Actor: maker}), http.StatusUnprocessableEntity, "INVALID_STATE")
	expectError(t, s.c.exec(t, inst.InstanceID, "tr_unknown", engine.ExecuteTransitionRequest{Actor: maker}), http.StatusUnprocessableEntity, "INVALID_STATE")
	require.Empty(t, s.c.available(t, inst.InstanceID, checker(3)).Items)

	got := s.c.getInstance(t, inst.InstanceID)
	require.Len(t, got.Votes, 2)
	require.EqualValues(t, 4, got.Version)
	require.Equal(t, []string{"checker_1", "checker_2"}, []string{got.Votes[0].ActorID, got.Votes[1].ActorID})

	// Audit: ordered, matching the sequence.
	audit := s.c.audit(t, inst.InstanceID)
	require.Equal(t, []string{"CREATED", "TRANSITIONED", "VOTE_RECORDED", "TRANSITIONED"}, auditActions(audit))
	require.Equal(t, []string{maker.ID, maker.ID, "checker_1", "checker_2"},
		[]string{audit[0].ActorID, audit[1].ActorID, audit[2].ActorID, audit[3].ActorID})
	require.Equal(t, "COMPLETED", audit[3].Outcome)
	require.Equal(t, "docs ok", audit[2].Details["comment"])
	for i := 1; i < len(audit); i++ {
		require.False(t, audit[i].OccurredAt.Before(audit[i-1].OccurredAt), "audit must be ordered")
	}

	// Entity lookup.
	var list struct {
		Items []domain.WorkflowInstance `json:"items"`
	}
	expect(t, s.c.do(t, http.MethodGet, "/v1/instances?entity_type=shipment&entity_id="+entityID, nil), http.StatusOK, &list)
	require.Len(t, list.Items, 1)
	require.Equal(t, inst.InstanceID, list.Items[0].InstanceID)
	expect(t, s.c.do(t, http.MethodGet, "/v1/instances?entity_type=shipment&entity_id=SHP-none", nil), http.StatusOK, &list)
	require.Empty(t, list.Items)
	expectError(t, s.c.do(t, http.MethodGet, "/v1/instances?entity_type=shipment", nil), http.StatusBadRequest, "INVALID_REQUEST")
	expectError(t, s.c.do(t, http.MethodGet, "/v1/instances/inst_does_not_exist", nil), http.StatusNotFound, "NOT_FOUND")
}

// 6. A single REJECT ends the round, moves to reject_state and skips the guard (A2, A3).
func (s *suite) rejectPath(t *testing.T) {
	s.c.createWorkflow(t, customsDef(t, "wf_reject"))
	inst := s.c.createInstance(t, engine.CreateInstanceRequest{
		WorkflowID: "wf_reject", CreatedBy: maker.ID, EntityContext: shipmentCtx(true, true, false, 250000),
	})
	s.c.execOK(t, inst.InstanceID, trSubmit, engine.ExecuteTransitionRequest{Actor: maker}, engine.OutcomeTransitioned)

	// Invoice above the limit and HS code unverified: approve is blocked by the guard...
	expectError(t, s.c.exec(t, inst.InstanceID, trApprove, engine.ExecuteTransitionRequest{Actor: checker(2), Decision: domain.VoteApprove}), http.StatusUnprocessableEntity, "GUARD_FAILED")
	item, ok := findAvailable(s.c.available(t, inst.InstanceID, checker(1)).Items, trApprove)
	require.True(t, ok)
	require.False(t, item.GuardPassed)
	require.Equal(t, []domain.VoteDecision{domain.VoteReject}, item.AllowedDecisions)

	// ...but reject is allowed.
	res := s.c.execOK(t, inst.InstanceID, trApprove, engine.ExecuteTransitionRequest{Actor: checker(1), Decision: domain.VoteReject, Comment: "value too high"}, engine.OutcomeRejected)
	require.Equal(t, domain.StatusRejected, res.Instance.Status)
	require.Equal(t, "rejected", res.Instance.CurrentState)
	require.EqualValues(t, 2, res.Instance.StateSeq)
	require.Equal(t, domain.VoteReject, res.Vote.Decision)

	expectError(t, s.c.exec(t, inst.InstanceID, trApprove, engine.ExecuteTransitionRequest{Actor: checker(3), Decision: domain.VoteApprove}), http.StatusUnprocessableEntity, "INVALID_STATE")
	got := s.c.getInstance(t, inst.InstanceID)
	require.Len(t, got.Votes, 1)
	require.Equal(t, []string{"CREATED", "TRANSITIONED", "REJECTED"}, auditActions(s.c.audit(t, inst.InstanceID)))

	// A REJECT on a non-approval transition is a bad request (A6).
	other := s.c.createInstance(t, engine.CreateInstanceRequest{WorkflowID: "wf_reject", CreatedBy: maker.ID, EntityContext: shipmentCtx(true, true, false, 1)})
	expectError(t, s.c.exec(t, other.InstanceID, trSubmit, engine.ExecuteTransitionRequest{Actor: maker, Decision: domain.VoteReject}), http.StatusBadRequest, "INVALID_REQUEST")
}

// 7. An in-flight v1 instance keeps v1 semantics after v2 is published; new instances get v2.
func (s *suite) versionPinning(t *testing.T) {
	s.c.createWorkflow(t, customsDef(t, "wf_pin"))
	ctxNoCOO := shipmentCtx(true, true, false, 5000)
	old := s.c.createInstance(t, engine.CreateInstanceRequest{WorkflowID: "wf_pin", CreatedBy: maker.ID, EntityContext: ctxNoCOO})
	require.Equal(t, 1, old.WorkflowVersion, "latest at creation time")

	v2 := s.c.publishVersion(t, strictCustoms(customsDef(t, "wf_pin")))
	require.Equal(t, 2, v2.Version)

	// v1 guard: no certificate of origin needed; v1 quorum: 2.
	res := s.c.execOK(t, old.InstanceID, trSubmit, engine.ExecuteTransitionRequest{Actor: maker}, engine.OutcomeTransitioned)
	require.Equal(t, 1, res.Instance.WorkflowVersion)
	res = s.c.execOK(t, old.InstanceID, trApprove, engine.ExecuteTransitionRequest{Actor: checker(1)}, engine.OutcomeVoteRecorded)
	require.Equal(t, 2, res.Approval.RequiredApprovals)
	require.Equal(t, "pending_check:tr_approve:1:1", res.Approval.RoundKey)
	s.c.execOK(t, old.InstanceID, trApprove, engine.ExecuteTransitionRequest{Actor: checker(2)}, engine.OutcomeTransitioned)

	// New instance: latest (v2) semantics.
	nw := s.c.createInstance(t, engine.CreateInstanceRequest{WorkflowID: "wf_pin", CreatedBy: maker.ID, EntityContext: ctxNoCOO})
	require.Equal(t, 2, nw.WorkflowVersion)
	expectError(t, s.c.exec(t, nw.InstanceID, trSubmit, engine.ExecuteTransitionRequest{Actor: maker}), http.StatusUnprocessableEntity, "GUARD_FAILED")
	s.c.execOK(t, nw.InstanceID, trSubmit, engine.ExecuteTransitionRequest{
		Actor: maker, EntityContext: map[string]any{"doc": map[string]any{"has_coo": true}},
	}, engine.OutcomeTransitioned)
	res = s.c.execOK(t, nw.InstanceID, trApprove, engine.ExecuteTransitionRequest{Actor: checker(1)}, engine.OutcomeVoteRecorded)
	require.Equal(t, 3, res.Approval.RequiredApprovals)
	require.Equal(t, "pending_check:tr_approve:2:1", res.Approval.RoundKey)

	// Explicit pinning to an old version still works; an unknown version is 404.
	pinned := s.c.createInstance(t, engine.CreateInstanceRequest{WorkflowID: "wf_pin", WorkflowVersion: 1, CreatedBy: maker.ID, EntityContext: ctxNoCOO})
	require.Equal(t, 1, pinned.WorkflowVersion)
	expectError(t, s.c.do(t, http.MethodPost, "/v1/instances", engine.CreateInstanceRequest{WorkflowID: "wf_pin", WorkflowVersion: 7, CreatedBy: maker.ID}),
		http.StatusNotFound, "NOT_FOUND")
	expectError(t, s.c.do(t, http.MethodPost, "/v1/instances", engine.CreateInstanceRequest{WorkflowID: "wf_pin"}),
		http.StatusBadRequest, "INVALID_REQUEST") // created_by is required
}

// A5. Re-entering a state starts a fresh approval round: earlier votes no longer count, and the
// same checker may vote again.
func (s *suite) roundReset(t *testing.T) {
	s.c.createWorkflow(t, sendBackDef("wf_sendback"))
	inst := s.c.createInstance(t, engine.CreateInstanceRequest{WorkflowID: "wf_sendback", CreatedBy: maker.ID, EntityType: "shipment", EntityID: "SB-" + randHex(4)})
	s.c.execOK(t, inst.InstanceID, "tr_submit", engine.ExecuteTransitionRequest{Actor: maker}, engine.OutcomeTransitioned)

	res := s.c.execOK(t, inst.InstanceID, "tr_release", engine.ExecuteTransitionRequest{Actor: checker(1)}, engine.OutcomeVoteRecorded)
	require.Equal(t, "review:tr_release:1:1", res.Approval.RoundKey)
	require.Equal(t, 1, res.Approval.ApproveCount)

	// checker_2 sends it back instead of approving: the open round is abandoned.
	res = s.c.execOK(t, inst.InstanceID, "tr_send_back", engine.ExecuteTransitionRequest{Actor: checker(2), Comment: "missing COO"}, engine.OutcomeTransitioned)
	require.Equal(t, "draft", res.Instance.CurrentState)
	require.Equal(t, domain.StatusActive, res.Instance.Status)
	require.EqualValues(t, 2, res.Instance.StateSeq)
	require.Empty(t, s.c.available(t, inst.InstanceID, checker(1)).Items)

	res = s.c.execOK(t, inst.InstanceID, "tr_submit", engine.ExecuteTransitionRequest{Actor: maker}, engine.OutcomeTransitioned)
	require.EqualValues(t, 3, res.Instance.StateSeq)

	// Fresh round: checker_1 may vote again and starts from zero.
	item, ok := findAvailable(s.c.available(t, inst.InstanceID, checker(1)).Items, "tr_release")
	require.True(t, ok, "checker_1 can vote again in the new round")
	require.Equal(t, 0, item.Approval.ApproveCount)
	require.Equal(t, "review:tr_release:1:3", item.Approval.RoundKey)
	res = s.c.execOK(t, inst.InstanceID, "tr_release", engine.ExecuteTransitionRequest{Actor: checker(1)}, engine.OutcomeVoteRecorded)
	require.Equal(t, "review:tr_release:1:3", res.Approval.RoundKey)
	require.Equal(t, 1, res.Approval.ApproveCount, "the stale vote from round 1 must not count")
	res = s.c.execOK(t, inst.InstanceID, "tr_release", engine.ExecuteTransitionRequest{Actor: checker(2)}, engine.OutcomeTransitioned)
	require.Equal(t, domain.StatusCompleted, res.Instance.Status)
	require.Equal(t, "released", res.Instance.CurrentState)

	got := s.c.getInstance(t, inst.InstanceID)
	require.Len(t, got.Votes, 3, "the stale vote stays in the history")
	require.Len(t, votesInRound(got.Votes, "review:tr_release:1:1"), 1)
	require.Len(t, votesInRound(got.Votes, "review:tr_release:1:3"), 2)
	require.Equal(t, []string{"CREATED", "TRANSITIONED", "VOTE_RECORDED", "TRANSITIONED", "TRANSITIONED", "VOTE_RECORDED", "TRANSITIONED"},
		auditActions(s.c.audit(t, inst.InstanceID)))
}

// A12. Available transitions depend on actor, roles, guard and context.
func (s *suite) availableTransitions(t *testing.T) {
	s.c.createWorkflow(t, customsDef(t, "wf_avail"))
	inst := s.c.createInstance(t, engine.CreateInstanceRequest{WorkflowID: "wf_avail", CreatedBy: maker.ID, EntityContext: shipmentCtx(false, true, false, 5000)})
	path := "/v1/instances/" + inst.InstanceID + "/available-transitions"

	require.Empty(t, s.c.available(t, inst.InstanceID, maker).Items, "guard false")
	require.Empty(t, s.c.available(t, inst.InstanceID, ops).Items, "no role")
	require.Empty(t, s.c.available(t, inst.InstanceID, checker(1)).Items, "checkers cannot submit")

	// POST: the body context is merged for evaluation only.
	var res engine.AvailableTransitionsResult
	expect(t, s.c.do(t, http.MethodPost, path, map[string]any{
		"actor":          maker,
		"entity_context": map[string]any{"doc": map[string]any{"has_invoice": true}},
	}), http.StatusOK, &res)
	require.Equal(t, []string{trSubmit}, ids(res.Items))
	require.True(t, res.Items[0].GuardPassed)
	require.False(t, res.Items[0].RequiresApproval)
	require.NotNil(t, res.Items[0].AllowedDecisions)
	require.Empty(t, res.Items[0].AllowedDecisions)
	require.Nil(t, res.Items[0].Approval)
	require.Empty(t, s.c.available(t, inst.InstanceID, maker).Items, "POST context must not be persisted")

	// Submit, then check the approval side; roles may also be repeated query params.
	s.c.execOK(t, inst.InstanceID, trSubmit, engine.ExecuteTransitionRequest{Actor: maker, EntityContext: map[string]any{"doc": map[string]any{"has_invoice": true}}}, engine.OutcomeTransitioned)
	expect(t, s.c.do(t, http.MethodGet, path+"?actor_id=lead_1&roles=ops_viewer&roles=compliance_lead", nil), http.StatusOK, &res)
	require.Equal(t, []string{trApprove}, ids(res.Items))
	require.Equal(t, 2, res.Items[0].Approval.RemainingApprovals)
	require.Empty(t, s.c.available(t, inst.InstanceID, maker).Items, "self-approval filtered")
	require.Empty(t, s.c.available(t, inst.InstanceID, ops).Items)

	// Approval guard false in a hypothetical context: still listed, but REJECT only.
	expect(t, s.c.do(t, http.MethodPost, path, map[string]any{
		"actor":          checker(1),
		"entity_context": map[string]any{"invoice": map[string]any{"amount": 1e6}},
	}), http.StatusOK, &res)
	require.Len(t, res.Items, 1)
	require.False(t, res.Items[0].GuardPassed)
	require.Equal(t, []domain.VoteDecision{domain.VoteReject}, res.Items[0].AllowedDecisions)

	expectError(t, s.c.do(t, http.MethodGet, path+"?roles=compliance_checker", nil), http.StatusBadRequest, "INVALID_REQUEST") // actor_id required
	expectError(t, s.c.do(t, http.MethodGet, "/v1/instances/inst_missing/available-transitions?actor_id=x", nil), http.StatusNotFound, "NOT_FOUND")
}

// 8. Concurrent approvers on QUORUM 2: exactly one TRANSITIONED, one VOTE_RECORDED, no lost votes.
func (s *suite) concurrentApprovers(t *testing.T) {
	const n = 15
	s.c.createWorkflow(t, customsDef(t, "wf_conc"))
	inst := s.c.createInstance(t, engine.CreateInstanceRequest{WorkflowID: "wf_conc", CreatedBy: maker.ID, EntityContext: shipmentCtx(true, true, false, 5000)})
	s.c.execOK(t, inst.InstanceID, trSubmit, engine.ExecuteTransitionRequest{Actor: maker}, engine.OutcomeTransitioned)

	type result struct {
		actor   string
		resp    response
		err     error
		outcome engine.Outcome
		code    string
	}
	results := make([]result, n)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			a := checker(100 + i)
			<-start
			r, err := s.c.call(http.MethodPost, transitionPath(inst.InstanceID, trApprove),
				engine.ExecuteTransitionRequest{Actor: a, Decision: domain.VoteApprove})
			res := result{actor: a.ID, resp: r, err: err}
			if err == nil && r.Status == http.StatusOK {
				var out engine.ExecuteTransitionResult
				if json.Unmarshal(r.Body, &out) == nil {
					res.outcome = out.Outcome
				}
			} else if err == nil {
				var e apiError
				if json.Unmarshal(r.Body, &e) == nil {
					res.code = e.Error.Code
				}
			}
			results[i] = res
		}(i)
	}
	close(start)
	wg.Wait()

	counts := map[string]int{}
	winners := map[string]engine.Outcome{}
	for _, r := range results {
		require.NoError(t, r.err, r.actor)
		require.Less(t, r.resp.Status, 500, "no 5xx allowed: %s", r.resp)
		switch {
		case r.resp.Status == http.StatusOK:
			counts[string(r.outcome)]++
			winners[r.actor] = r.outcome
		case r.resp.Status == http.StatusUnprocessableEntity && r.code == "INVALID_STATE":
			counts["INVALID_STATE"]++
		case r.resp.Status == http.StatusConflict && r.code == "VERSION_CONFLICT":
			counts["VERSION_CONFLICT"]++
		default:
			t.Errorf("unexpected response for %s: %s", r.actor, r.resp)
		}
	}
	t.Logf("concurrent approvers (%s): %v", s.driver, counts)
	require.Equal(t, 1, counts[string(engine.OutcomeTransitioned)], "%v", counts)
	require.Equal(t, 1, counts[string(engine.OutcomeVoteRecorded)], "%v", counts)
	require.LessOrEqual(t, counts["VERSION_CONFLICT"], 1, "%v", counts)
	require.Equal(t, n-2, counts["INVALID_STATE"]+counts["VERSION_CONFLICT"], "%v", counts)

	got := s.c.getInstance(t, inst.InstanceID)
	require.Equal(t, domain.StatusCompleted, got.Status)
	require.EqualValues(t, 4, got.Version, "create, submit, vote, final vote")
	round := votesInRound(got.Votes, "pending_check:tr_approve:1:1")
	require.Len(t, round, 2)
	require.Len(t, got.Votes, 2)
	for _, v := range round {
		_, ok := winners[v.ActorID]
		require.True(t, ok, "vote of %s has no successful response (winners %v)", v.ActorID, winners)
	}
	audit := s.c.audit(t, inst.InstanceID)
	require.Equal(t, []string{"CREATED", "TRANSITIONED", "VOTE_RECORDED", "TRANSITIONED"}, auditActions(audit))
	for _, e := range audit[2:] {
		_, ok := winners[e.ActorID]
		require.True(t, ok, "audit actor %s is not a winner", e.ActorID)
	}
}

// 11. Tenant isolation: invisible resources are 404, never 403.
func (s *suite) tenantIsolation(t *testing.T) {
	a, b := withTenant("tenant_a"), withTenant("tenant_b")
	def := customsDef(t, "wf_tenant")
	created := s.c.createWorkflow(t, def, a)
	require.Equal(t, "tenant_a", created.TenantID)

	mismatch := customsDef(t, "wf_tenant_mismatch")
	mismatch.TenantID = "tenant_b"
	expectError(t, s.c.do(t, http.MethodPost, "/v1/workflows", mismatch, a), http.StatusBadRequest, "INVALID_REQUEST")

	expectError(t, s.c.do(t, http.MethodGet, "/v1/workflows/wf_tenant", nil, b), http.StatusNotFound, "NOT_FOUND")
	expectError(t, s.c.do(t, http.MethodGet, "/v1/workflows/wf_tenant/versions/1", nil, b), http.StatusNotFound, "NOT_FOUND")
	expectError(t, s.c.do(t, http.MethodPost, "/v1/workflows/wf_tenant/versions", customsDef(t, "wf_tenant"), b), http.StatusNotFound, "NOT_FOUND")
	expectError(t, s.c.do(t, http.MethodPost, "/v1/instances",
		engine.CreateInstanceRequest{WorkflowID: "wf_tenant", CreatedBy: maker.ID}, b), http.StatusNotFound, "NOT_FOUND")
	// Tenant-less resources are invisible to a tenant caller too (strict visibility).
	expectError(t, s.c.do(t, http.MethodGet, "/v1/workflows/wf_customs", nil, a), http.StatusNotFound, "NOT_FOUND")

	entityID := "TEN-" + randHex(4)
	inst := s.c.createInstance(t, engine.CreateInstanceRequest{
		WorkflowID: "wf_tenant", CreatedBy: maker.ID, EntityType: "shipment", EntityID: entityID, EntityContext: shipmentCtx(true, true, false, 10),
	}, a)
	require.Equal(t, "tenant_a", inst.TenantID)

	id := inst.InstanceID
	expectError(t, s.c.do(t, http.MethodGet, "/v1/instances/"+id, nil, b), http.StatusNotFound, "NOT_FOUND")
	expectError(t, s.c.do(t, http.MethodGet, "/v1/instances/"+id+"/audit", nil, b), http.StatusNotFound, "NOT_FOUND")
	expectError(t, s.c.do(t, http.MethodGet, "/v1/instances/"+id+"/available-transitions?actor_id=usr_maker&roles=agent_maker", nil, b), http.StatusNotFound, "NOT_FOUND")
	expectError(t, s.c.do(t, http.MethodPost, transitionPath(id, trSubmit), engine.ExecuteTransitionRequest{Actor: maker}, b), http.StatusNotFound, "NOT_FOUND")
	var list struct {
		Items []domain.WorkflowInstance `json:"items"`
	}
	expect(t, s.c.do(t, http.MethodGet, "/v1/instances?entity_type=shipment&entity_id="+entityID, nil, b), http.StatusOK, &list)
	require.Empty(t, list.Items)

	// The owner tenant (and the unscoped single-tenant view) see it.
	expect(t, s.c.do(t, http.MethodGet, "/v1/instances?entity_type=shipment&entity_id="+entityID, nil, a), http.StatusOK, &list)
	require.Len(t, list.Items, 1)
	require.Equal(t, id, s.c.getInstance(t, id, a).InstanceID)
	require.Equal(t, "tenant_a", s.c.getInstance(t, id).TenantID)
	var res engine.ExecuteTransitionResult
	expect(t, s.c.exec(t, id, trSubmit, engine.ExecuteTransitionRequest{Actor: maker}, a), http.StatusOK, &res)
	require.Equal(t, engine.OutcomeTransitioned, res.Outcome)
}

// Part of 10. An instance whose events the receiver fails with 500 a few times.
func (s *suite) webhookRetryInstance(t *testing.T) {
	inst := s.c.createInstance(t, engine.CreateInstanceRequest{
		WorkflowID: "wf_customs", WorkflowVersion: 1, CreatedBy: maker.ID,
		EntityType: "shipment", EntityID: retryEntityPrefix + randHex(4), EntityContext: shipmentCtx(true, true, false, 10),
	})
	s.c.execOK(t, inst.InstanceID, trSubmit, engine.ExecuteTransitionRequest{Actor: maker}, engine.OutcomeTransitioned)
	s.c.execOK(t, inst.InstanceID, trApprove, engine.ExecuteTransitionRequest{Actor: checker(1)}, engine.OutcomeVoteRecorded)
}

var lifecycleEvent = map[string]string{
	domain.AuditActionCreated:      domain.EventInstanceCreated,
	domain.AuditActionTransitioned: domain.EventTransitionCompleted,
	domain.AuditActionVoteRecorded: domain.EventVoteRecorded,
	domain.AuditActionRejected:     domain.EventTransitionRejected,
}

// 10. Every committed audit entry produced exactly one signed lifecycle webhook (plus the
// post-action events), delivered, deduped and consistent with the audit trail.
func (s *suite) webhookDelivery(t *testing.T) {
	instances := s.c.createdInstances()
	require.NotEmpty(t, instances)
	want := map[string][]string{} // instance -> lifecycle event types in commit order
	wantPost := map[string]int{}  // instance -> expected post-action ("shipment.released") events
	total := 0
	for _, id := range instances {
		for _, e := range s.c.audit(t, id) {
			typ, ok := lifecycleEvent[e.Action]
			require.True(t, ok, "unknown audit action %q", e.Action)
			want[id] = append(want[id], typ)
			total++
			if e.Action == domain.AuditActionTransitioned && e.TransitionID == "tr_release" {
				wantPost[id]++
				total++
			}
		}
	}

	eventually(t, 30*time.Second, func() (bool, string) {
		snap := s.rcv.snapshot()
		got := 0
		for _, id := range instances {
			got += len(snap.byInstance()[id])
		}
		return got == total, fmt.Sprintf("received %d of %d expected events (%d accepted overall, %d invalid signatures, problems %v)",
			got, total, len(snap.accepted), snap.invalidSig, snap.problems)
	})

	snap := s.rcv.snapshot()
	require.Zero(t, snap.invalidSig, "invalid signatures")
	require.Empty(t, snap.problems, "protocol problems")
	require.Len(t, snap.accepted, total, "no unexpected events")

	byInst := snap.byInstance()
	for _, id := range instances {
		var lifecycle, post []delivery
		for _, d := range byInst[id] {
			if d.Payload.PostAction != nil {
				post = append(post, d)
			} else {
				lifecycle = append(lifecycle, d)
			}
		}
		// Delivery order is not guaranteed (parallel relay): order by instance version.
		sort.Slice(lifecycle, func(i, j int) bool {
			return lifecycle[i].Payload.Instance.Version < lifecycle[j].Payload.Instance.Version
		})
		gotTypes := make([]string, len(lifecycle))
		for i, d := range lifecycle {
			gotTypes[i] = d.EventType
			require.EqualValues(t, i+1, d.Payload.Instance.Version, "instance %s: lifecycle event versions must be 1..n", id)
			require.Equal(t, id, d.Payload.Instance.InstanceID)
			require.False(t, d.Payload.OccurredAt.IsZero())
			if d.EventType == domain.EventInstanceCreated {
				require.Nil(t, d.Payload.Transition)
			} else {
				require.NotNil(t, d.Payload.Transition)
			}
			if d.EventType == domain.EventVoteRecorded || d.EventType == domain.EventTransitionRejected {
				require.NotNil(t, d.Payload.Vote)
				require.NotNil(t, d.Payload.Approval)
			}
		}
		require.Equal(t, want[id], gotTypes, "instance %s: webhook types vs audit trail", id)
		require.Len(t, post, wantPost[id], "instance %s post-action events", id)
		for _, d := range post {
			require.Equal(t, "shipment.released", d.EventType)
			require.Equal(t, "shipment.released", d.Payload.PostAction.Target)
			require.Equal(t, domain.StatusCompleted, d.Payload.Instance.Status)
		}
	}

	// Tenant propagation.
	for _, d := range snap.accepted {
		if d.Payload.Instance.WorkflowID == "wf_tenant" {
			require.Equal(t, "tenant_a", d.Payload.TenantID)
		}
	}

	// Retries: every event of the RETRY- instance failed failTimes times, then was delivered
	// again under the same X-Event-ID and accepted exactly once.
	retried, redelivered := 0, 0
	for id, d := range snap.accepted {
		attempts := snap.attempts[id]
		if len(attempts) > 1 {
			redelivered++
		}
		if !strings.HasPrefix(d.Payload.Instance.EntityID, retryEntityPrefix) {
			continue
		}
		retried++
		require.GreaterOrEqual(t, len(attempts), failTimes+1, "event %s", id)
		for i, a := range attempts {
			require.Equal(t, id, a.EventID)
			if i < failTimes {
				require.Equal(t, http.StatusInternalServerError, a.Status)
			}
		}
		require.Equal(t, http.StatusOK, attempts[failTimes].Status)
	}
	require.Equal(t, 3, retried, "created, transition.completed and vote.recorded of the retry instance")
	t.Logf("webhooks (%s): %d events accepted, %d redelivered at least once, 0 invalid signatures", s.driver, len(snap.accepted), redelivered)

	// Sanity: a forged delivery is rejected by signature verification.
	require.False(t, outbox.Verify([]byte(webhookSecret), []byte(`{}`), outbox.Sign([]byte("other"), []byte(`{}`))))
}
