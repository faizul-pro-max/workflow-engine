package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/faizulg/workflow-engine/internal/definition"
	"github.com/faizulg/workflow-engine/internal/domain"
	"github.com/faizulg/workflow-engine/internal/engine"
	"github.com/faizulg/workflow-engine/internal/ports"
	"github.com/faizulg/workflow-engine/internal/rules"
)

func quietLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func newTestServer(t *testing.T, f *fakeService, opts Options) *httptest.Server {
	t.Helper()
	if opts.Logger == nil {
		opts.Logger = quietLogger()
	}
	srv := httptest.NewServer(NewServer(f, opts))
	t.Cleanup(srv.Close)
	return srv
}

type resp struct {
	status int
	header http.Header
	body   []byte
}

func (r resp) json(t *testing.T) map[string]any {
	t.Helper()
	var m map[string]any
	require.NoError(t, json.Unmarshal(r.body, &m), string(r.body))
	return m
}

func (r resp) errCode(t *testing.T) string {
	t.Helper()
	var b ErrorBody
	require.NoError(t, json.Unmarshal(r.body, &b), string(r.body))
	return b.Error.Code
}

func do(t *testing.T, srv *httptest.Server, method, path, body string, headers ...string) resp {
	t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, srv.URL+path, rd)
	require.NoError(t, err)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	res, err := srv.Client().Do(req)
	require.NoError(t, err)
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	require.NoError(t, err)
	return resp{status: res.StatusCode, header: res.Header, body: b}
}

var ts = time.Date(2026, 3, 4, 5, 6, 7, 8_000_000, time.UTC)

func sampleInstance() domain.WorkflowInstance {
	return domain.WorkflowInstance{
		InstanceID: "inst_1", WorkflowID: "wf_customs", WorkflowVersion: 1, CurrentState: "draft",
		Status: domain.StatusActive, Version: 1, CreatedBy: "usr_maker", EntityType: "shipment", EntityID: "sh_1",
		EntityContext: map[string]any{"doc": map[string]any{"has_invoice": true}}, CreatedAt: ts, UpdatedAt: ts,
	}
}

const defJSON = `{"workflow_id":"wf_customs","name":"Customs","initial_state":"draft","version":7,
"states":[{"id":"draft","label":"Draft","type":"INITIAL"},{"id":"done","label":"Done","type":"FINAL"}],
"transitions":[{"id":"tr_submit","name":"Submit","from":"draft","to":"done","allowed_roles":["maker"],"approval_config":{"required":false}}],
"unknown_field":123}`

// --- health ---

func TestHealthz(t *testing.T) {
	srv := newTestServer(t, &fakeService{}, Options{APIToken: "tok", RequireTenant: true})
	r := do(t, srv, "GET", "/healthz", "")
	require.Equal(t, 200, r.status)
	require.JSONEq(t, `{"status":"ok"}`, string(r.body))
	require.Equal(t, "application/json", r.header.Get("Content-Type"))
}

func TestReadyz(t *testing.T) {
	var fail error
	srv := newTestServer(t, &fakeService{}, Options{Ready: func(context.Context) error { return fail }})
	r := do(t, srv, "GET", "/readyz", "")
	require.Equal(t, 200, r.status)
	require.JSONEq(t, `{"status":"ok"}`, string(r.body))

	fail = errors.New("db down")
	r = do(t, srv, "GET", "/readyz", "")
	require.Equal(t, 503, r.status)
	require.JSONEq(t, `{"status":"unavailable"}`, string(r.body))

	srv2 := newTestServer(t, &fakeService{}, Options{})
	require.Equal(t, 200, do(t, srv2, "GET", "/readyz", "").status)
}

// --- workflows ---

func TestCreateWorkflow(t *testing.T) {
	f := &fakeService{}
	srv := newTestServer(t, f, Options{})
	r := do(t, srv, "POST", "/v1/workflows", defJSON, "X-Tenant-ID", "t1")
	require.Equal(t, 201, r.status, string(r.body))
	require.Equal(t, "/v1/workflows/wf_customs/versions/1", r.header.Get("Location"))
	var got domain.WorkflowDefinition
	require.NoError(t, json.Unmarshal(r.body, &got))
	require.Equal(t, 1, got.Version)
	require.Equal(t, "t1", got.TenantID)
	last := f.Last()
	require.Equal(t, "CreateWorkflow", last.Method)
	require.Equal(t, "t1", last.TenantID)
	require.Equal(t, "wf_customs", last.Definition.WorkflowID)
	require.Len(t, last.Definition.States, 2)
	require.Equal(t, []string{"maker"}, last.Definition.Transitions[0].AllowedRoles)
}

func TestCreateWorkflowTenantMismatch(t *testing.T) {
	f := &fakeService{}
	srv := newTestServer(t, f, Options{})
	body := strings.Replace(defJSON, `"name"`, `"tenant_id":"t2","name"`, 1)
	r := do(t, srv, "POST", "/v1/workflows", body, "X-Tenant-ID", "t1")
	require.Equal(t, 400, r.status)
	require.Equal(t, CodeInvalidRequest, r.errCode(t))
	require.Empty(t, f.Last().Method)

	// Equal tenant is fine.
	body = strings.Replace(defJSON, `"name"`, `"tenant_id":"t1","name"`, 1)
	require.Equal(t, 201, do(t, srv, "POST", "/v1/workflows", body, "X-Tenant-ID", "t1").status)
}

func TestCreateWorkflowAlreadyExists(t *testing.T) {
	srv := newTestServer(t, &fakeService{err: fmt.Errorf("create: %w", ports.ErrAlreadyExists)}, Options{})
	r := do(t, srv, "POST", "/v1/workflows", defJSON)
	require.Equal(t, 409, r.status)
	require.Equal(t, CodeAlreadyExists, r.errCode(t))
}

func TestCreateWorkflowInvalidDefinitionDetails(t *testing.T) {
	issues := []definition.Issue{{Path: "transitions[0].guard_expression", Code: definition.CodeCELCompileError, Message: "bad", Severity: definition.SeverityError}}
	srv := newTestServer(t, &fakeService{err: (&definition.Result{Issues: issues}).Err()}, Options{})
	r := do(t, srv, "POST", "/v1/workflows", defJSON)
	require.Equal(t, 400, r.status)
	var b ErrorBody
	require.NoError(t, json.Unmarshal(r.body, &b))
	require.Equal(t, CodeInvalidDefinition, b.Error.Code)
	details, ok := b.Error.Details.([]any)
	require.True(t, ok, string(r.body))
	require.Len(t, details, 1)
	d := details[0].(map[string]any)
	require.Equal(t, "transitions[0].guard_expression", d["path"])
	require.Equal(t, "CEL_COMPILE_ERROR", d["code"])
	require.Equal(t, "error", d["severity"])
}

func TestPublishVersion(t *testing.T) {
	f := &fakeService{}
	srv := newTestServer(t, f, Options{})
	r := do(t, srv, "POST", "/v1/workflows/wf_customs/versions", defJSON)
	require.Equal(t, 201, r.status, string(r.body))
	require.Equal(t, "/v1/workflows/wf_customs/versions/2", r.header.Get("Location"))
	last := f.Last()
	require.Equal(t, "PublishVersion", last.Method)
	require.Equal(t, "wf_customs", last.WorkflowID)
	require.Equal(t, "", last.TenantID)

	// Empty body workflow_id is filled from the path.
	body := strings.Replace(defJSON, `"workflow_id":"wf_customs"`, `"workflow_id":""`, 1)
	r = do(t, srv, "POST", "/v1/workflows/wf_customs/versions", body)
	require.Equal(t, 201, r.status)
	require.Equal(t, "wf_customs", f.Last().Definition.WorkflowID)
}

func TestPublishVersionPathMismatch(t *testing.T) {
	f := &fakeService{}
	srv := newTestServer(t, f, Options{})
	r := do(t, srv, "POST", "/v1/workflows/other/versions", defJSON)
	require.Equal(t, 400, r.status)
	require.Equal(t, CodeInvalidRequest, r.errCode(t))
	require.Empty(t, f.Last().Method)
}

func TestPublishVersionNotFound(t *testing.T) {
	srv := newTestServer(t, &fakeService{err: ports.ErrNotFound}, Options{})
	r := do(t, srv, "POST", "/v1/workflows/wf_customs/versions", defJSON)
	require.Equal(t, 404, r.status)
	require.Equal(t, CodeNotFound, r.errCode(t))
}

func TestGetWorkflow(t *testing.T) {
	f := &fakeService{def: domain.WorkflowDefinition{WorkflowID: "wf_customs", Version: 3, InitialState: "draft",
		States: []domain.StateSpec{}, Transitions: []domain.TransitionSpec{}, CreatedAt: ts}}
	srv := newTestServer(t, f, Options{})

	r := do(t, srv, "GET", "/v1/workflows/wf_customs", "", "X-Tenant-ID", "t9")
	require.Equal(t, 200, r.status)
	require.Equal(t, float64(3), r.json(t)["version"])
	last := f.Last()
	require.Equal(t, call{Method: "GetDefinition", TenantID: "t9", WorkflowID: "wf_customs", Version: 0}, last)

	r = do(t, srv, "GET", "/v1/workflows/wf_customs/versions/2", "")
	require.Equal(t, 200, r.status)
	require.Equal(t, 2, f.Last().Version)

	for _, bad := range []string{"0", "-1", "abc", "1.5"} {
		r = do(t, srv, "GET", "/v1/workflows/wf_customs/versions/"+bad, "")
		require.Equal(t, 400, r.status, bad)
		require.Equal(t, CodeInvalidRequest, r.errCode(t))
	}
}

func TestValidateWorkflow(t *testing.T) {
	f := &fakeService{validation: definition.Result{Issues: []definition.Issue{
		{Path: "states[1]", Code: definition.CodeUnreachableState, Message: "unreachable", Severity: definition.SeverityWarning},
	}}}
	srv := newTestServer(t, f, Options{})
	r := do(t, srv, "POST", "/v1/workflows/validate", defJSON)
	require.Equal(t, 200, r.status)
	m := r.json(t)
	require.Equal(t, true, m["valid"])
	require.Len(t, m["issues"], 1)
	require.Equal(t, "ValidateDefinition", f.Last().Method)
	require.Equal(t, "wf_customs", f.Last().ValidatedDef.WorkflowID)

	f.validation = definition.Result{Issues: []definition.Issue{{Code: definition.CodeEmptyStates, Severity: definition.SeverityError}}}
	m = do(t, srv, "POST", "/v1/workflows/validate", defJSON).json(t)
	require.Equal(t, false, m["valid"])

	f.validation = definition.Result{} // nil issues => []
	r = do(t, srv, "POST", "/v1/workflows/validate", defJSON)
	require.JSONEq(t, `{"valid":true,"issues":[]}`, string(r.body))
}

func TestValidateCEL(t *testing.T) {
	f := &fakeService{}
	srv := newTestServer(t, f, Options{})
	r := do(t, srv, "POST", "/v1/cel/validate", `{"expression":"doc.x == true"}`)
	require.Equal(t, 200, r.status)
	require.JSONEq(t, `{"valid":true,"issues":[]}`, string(r.body))
	require.Equal(t, "doc.x == true", f.Last().Expression)

	f.exprErr = &rules.CompileError{Expression: "doc.", Issues: []rules.Issue{{Message: "Syntax error", Line: 1, Column: 4}}}
	r = do(t, srv, "POST", "/v1/cel/validate", `{"expression":"doc."}`)
	require.Equal(t, 200, r.status)
	require.JSONEq(t, `{"valid":false,"issues":[{"message":"Syntax error","line":1,"column":4}]}`, string(r.body))

	f.exprErr = errors.New("evaluator exploded")
	r = do(t, srv, "POST", "/v1/cel/validate", `{"expression":"x"}`)
	require.Equal(t, 500, r.status)
	require.Equal(t, CodeInternal, r.errCode(t))
}

// --- instances ---

func TestCreateInstance(t *testing.T) {
	f := &fakeService{inst: sampleInstance()}
	srv := newTestServer(t, f, Options{})
	r := do(t, srv, "POST", "/v1/instances",
		`{"workflow_id":"wf_customs","workflow_version":1,"entity_type":"shipment","entity_id":"sh_1","created_by":"usr_maker","entity_context":{"doc":{"has_invoice":true}},"tenant_id":"evil"}`,
		"X-Tenant-ID", "t1")
	require.Equal(t, 201, r.status, string(r.body))
	require.Equal(t, "/v1/instances/inst_1", r.header.Get("Location"))
	var got domain.WorkflowInstance
	require.NoError(t, json.Unmarshal(r.body, &got))
	require.Equal(t, sampleInstance(), got)
	req := f.Last().Create
	require.Equal(t, engine.CreateInstanceRequest{TenantID: "t1", WorkflowID: "wf_customs", WorkflowVersion: 1,
		EntityType: "shipment", EntityID: "sh_1", CreatedBy: "usr_maker",
		EntityContext: map[string]any{"doc": map[string]any{"has_invoice": true}}}, req)
}

func TestListInstances(t *testing.T) {
	f := &fakeService{list: []domain.WorkflowInstance{sampleInstance()}}
	srv := newTestServer(t, f, Options{})
	r := do(t, srv, "GET", "/v1/instances?entity_type=shipment&entity_id=sh_1", "", "X-Tenant-ID", "t1")
	require.Equal(t, 200, r.status)
	m := r.json(t)
	require.Len(t, m["items"], 1)
	require.Equal(t, call{Method: "ListInstancesByEntity", TenantID: "t1", EntityType: "shipment", EntityID: "sh_1"}, f.Last())

	f.list = nil
	r = do(t, srv, "GET", "/v1/instances?entity_type=shipment&entity_id=sh_2", "")
	require.JSONEq(t, `{"items":[]}`, string(r.body))

	for _, q := range []string{"", "?entity_type=shipment", "?entity_id=sh_1", "?entity_type=&entity_id=x"} {
		r = do(t, srv, "GET", "/v1/instances"+q, "")
		require.Equal(t, 400, r.status, q)
		require.Equal(t, CodeInvalidRequest, r.errCode(t))
	}
}

func TestGetInstance(t *testing.T) {
	inst := sampleInstance()
	inst.Votes = []domain.ApprovalVote{{VoteID: "vote_1", InstanceID: "inst_1", ActorID: "u2", Decision: domain.VoteApprove, Roles: []string{"checker"}, VotedAt: ts}}
	f := &fakeService{inst: inst}
	srv := newTestServer(t, f, Options{})
	r := do(t, srv, "GET", "/v1/instances/inst_1", "", "X-Tenant-ID", "t1")
	require.Equal(t, 200, r.status)
	var got domain.WorkflowInstance
	require.NoError(t, json.Unmarshal(r.body, &got))
	require.Equal(t, inst, got)
	require.Equal(t, call{Method: "GetInstance", TenantID: "t1", InstanceID: "inst_1"}, f.Last())
}

func TestAvailableTransitionsGET(t *testing.T) {
	f := &fakeService{available: engine.AvailableTransitionsResult{InstanceID: "inst_1", CurrentState: "draft",
		Status: domain.StatusActive, Version: 1, Items: []engine.AvailableTransition{{ID: "tr_submit", Name: "Submit", From: "draft", To: "done", GuardPassed: true}}}}
	srv := newTestServer(t, f, Options{})
	r := do(t, srv, "GET", "/v1/instances/inst_1/available-transitions?actor_id=u1&roles=a,b&roles=c&roles=,%20d%20", "", "X-Tenant-ID", "t1")
	require.Equal(t, 200, r.status, string(r.body))
	req := f.Last().Available
	require.Equal(t, engine.AvailableTransitionsRequest{TenantID: "t1", InstanceID: "inst_1",
		Actor: engine.Actor{ID: "u1", Roles: []string{"a", "b", "c", "d"}}}, req)
	m := r.json(t)
	items := m["items"].([]any)
	require.Len(t, items, 1)
	require.Equal(t, []any{}, items[0].(map[string]any)["allowed_decisions"], "never null")

	// No roles => empty, non-nil.
	do(t, srv, "GET", "/v1/instances/inst_1/available-transitions?actor_id=u1", "")
	require.Equal(t, []string{}, f.Last().Available.Actor.Roles)

	// Nil items => [].
	f.available = engine.AvailableTransitionsResult{InstanceID: "inst_1"}
	m = do(t, srv, "GET", "/v1/instances/inst_1/available-transitions?actor_id=u1", "").json(t)
	require.Equal(t, []any{}, m["items"])
}

func TestParseRoles(t *testing.T) {
	require.Equal(t, []string{"a", "b", "c"}, parseRoles([]string{"a,b", "c"}))
	require.Equal(t, []string{}, parseRoles(nil))
	require.Equal(t, []string{"x"}, parseRoles([]string{" , x ,"}))
}

func TestAvailableTransitionsPOST(t *testing.T) {
	f := &fakeService{available: engine.AvailableTransitionsResult{InstanceID: "inst_1", Items: []engine.AvailableTransition{}}}
	srv := newTestServer(t, f, Options{})
	r := do(t, srv, "POST", "/v1/instances/inst_1/available-transitions",
		`{"actor":{"id":"u1","roles":["checker"]},"entity_context":{"invoice":{"amount":45000}},"instance_id":"ignored"}`)
	require.Equal(t, 200, r.status, string(r.body))
	require.Equal(t, engine.AvailableTransitionsRequest{InstanceID: "inst_1", Actor: engine.Actor{ID: "u1", Roles: []string{"checker"}},
		EntityContext: map[string]any{"invoice": map[string]any{"amount": float64(45000)}}}, f.Last().Available)
	require.JSONEq(t, `{"instance_id":"inst_1","current_state":"","status":"","version":0,"items":[]}`, string(r.body))
}

func TestExecuteTransition(t *testing.T) {
	inst := sampleInstance()
	vote := &domain.ApprovalVote{VoteID: "vote_1", Decision: domain.VoteApprove, Roles: []string{"checker"}, VotedAt: ts}
	f := &fakeService{execute: engine.ExecuteTransitionResult{Outcome: engine.OutcomeVoteRecorded, Instance: inst, Vote: vote,
		Approval: &engine.ApprovalProgress{RoundKey: "draft:tr:1:0", Strategy: domain.ApprovalQuorum, ApproveCount: 1, RequiredApprovals: 2, RemainingApprovals: 1}}}
	srv := newTestServer(t, f, Options{})
	r := do(t, srv, "POST", "/v1/instances/inst_1/transitions/tr_approve",
		`{"actor":{"id":"usr_982","roles":["compliance_checker"]},"decision":"APPROVE","comment":"ok","entity_context":{"doc":{"hs_verified":true}}}`,
		"X-Tenant-ID", "t1")
	require.Equal(t, 200, r.status, string(r.body))
	require.Equal(t, engine.ExecuteTransitionRequest{TenantID: "t1", InstanceID: "inst_1", TransitionID: "tr_approve",
		Actor: engine.Actor{ID: "usr_982", Roles: []string{"compliance_checker"}}, Decision: domain.VoteApprove, Comment: "ok",
		EntityContext: map[string]any{"doc": map[string]any{"hs_verified": true}}}, f.Last().Execute)
	var got engine.ExecuteTransitionResult
	require.NoError(t, json.Unmarshal(r.body, &got))
	require.Equal(t, f.execute, got)
	m := r.json(t)
	require.Equal(t, "VOTE_RECORDED", m["outcome"])
	require.Equal(t, float64(1), m["approval"].(map[string]any)["remaining_approvals"])
}

func TestAuditTrail(t *testing.T) {
	f := &fakeService{audit: []domain.AuditEntry{{EventID: "evt_1", InstanceID: "inst_1", Action: domain.AuditActionCreated, OccurredAt: ts}}}
	srv := newTestServer(t, f, Options{})
	r := do(t, srv, "GET", "/v1/instances/inst_1/audit", "")
	require.Equal(t, 200, r.status)
	var got itemsResponse[domain.AuditEntry]
	require.NoError(t, json.Unmarshal(r.body, &got))
	require.Equal(t, f.audit, got.Items)
	require.Equal(t, call{Method: "GetAuditTrail", InstanceID: "inst_1"}, f.Last())

	f.audit = nil
	require.JSONEq(t, `{"items":[]}`, string(do(t, srv, "GET", "/v1/instances/inst_1/audit", "").body))

	f.err = ports.ErrNotFound
	require.Equal(t, 404, do(t, srv, "GET", "/v1/instances/inst_x/audit", "").status)
}

// --- error mapping ---

func TestErrorMappingTable(t *testing.T) {
	cases := []struct {
		err    error
		status int
		code   string
	}{
		{fmt.Errorf("%w: actor.id is required", engine.ErrInvalidRequest), 400, CodeInvalidRequest},
		{&definition.ValidationError{Issues: []definition.Issue{{Code: "X", Severity: "error"}}}, 400, CodeInvalidDefinition},
		{fmt.Errorf("publish: %w", &rules.CompileError{Issues: []rules.Issue{{Message: "m"}}}), 400, CodeInvalidExpression},
		{errUnauthorized, 401, CodeUnauthorized},
		{fmt.Errorf("x: %w", ports.ErrForbidden), 403, CodeForbidden},
		{fmt.Errorf("x: %w", ports.ErrNotFound), 404, CodeNotFound},
		{fmt.Errorf("x: %w", ports.ErrVersionConflict), 409, CodeVersionConflict},
		{fmt.Errorf("x: %w", ports.ErrAlreadyExists), 409, CodeAlreadyExists},
		{fmt.Errorf("x: %w", rules.ErrEvaluation), 422, CodeGuardEvaluationError},
		{fmt.Errorf("x: %w", ports.ErrGuardFailed), 422, CodeGuardFailed},
		{fmt.Errorf("x: %w", ports.ErrDuplicateVote), 422, CodeDuplicateVote},
		{fmt.Errorf("x: %w", ports.ErrInvalidState), 422, CodeInvalidState},
		{errors.New("pq: connection refused at 10.0.0.1"), 500, CodeInternal},
		{engine.ErrNotImplemented, 500, CodeInternal},
	}
	f := &fakeService{}
	srv := newTestServer(t, f, Options{})
	for _, tc := range cases {
		f.err = tc.err
		r := do(t, srv, "POST", "/v1/instances/inst_1/transitions/tr_1", `{"actor":{"id":"u"}}`)
		require.Equal(t, tc.status, r.status, tc.err.Error())
		var b ErrorBody
		require.NoError(t, json.Unmarshal(r.body, &b))
		require.Equal(t, tc.code, b.Error.Code)
		require.NotEmpty(t, b.Error.Message)
		require.Equal(t, "application/json", r.header.Get("Content-Type"))
		switch tc.code {
		case CodeInvalidDefinition, CodeInvalidExpression:
			require.NotNil(t, b.Error.Details)
		case CodeInternal:
			require.Equal(t, "internal server error", b.Error.Message, "internal errors are not leaked")
			require.Nil(t, b.Error.Details)
		default:
			require.Nil(t, b.Error.Details)
		}
	}
}

func TestErrorMappingOrder(t *testing.T) {
	// An error matching several rows takes the first row of the table.
	status, body := mapError(errors.Join(ports.ErrNotFound, engine.ErrInvalidRequest))
	require.Equal(t, 400, status)
	require.Equal(t, CodeInvalidRequest, body.Error.Code)

	status, body = mapError(errors.Join(ports.ErrInvalidState, ports.ErrForbidden))
	require.Equal(t, 403, status)
	require.Equal(t, CodeForbidden, body.Error.Code)

	status, body = mapError(errors.Join(ports.ErrAlreadyExists, ports.ErrVersionConflict))
	require.Equal(t, 409, status)
	require.Equal(t, CodeVersionConflict, body.Error.Code)

	// Evaluation error wins over guard failed.
	_, body = mapError(errors.Join(ports.ErrGuardFailed, rules.ErrEvaluation))
	require.Equal(t, CodeGuardEvaluationError, body.Error.Code)

	// CompileError detail rows serialise as rules.Issue.
	_, body = mapError(&rules.CompileError{Issues: []rules.Issue{{Message: "m", Line: 1, Column: 2}}})
	b, _ := json.Marshal(body)
	require.JSONEq(t, `{"error":{"code":"INVALID_EXPRESSION","message":"guard expression compile error: m","details":[{"message":"m","line":1,"column":2}]}}`, string(b))
}

// --- request decoding ---

func TestBadJSON(t *testing.T) {
	f := &fakeService{}
	srv := newTestServer(t, f, Options{})
	for name, body := range map[string]string{
		"malformed":  `{"workflow_id":`,
		"wrong type": `{"workflow_id":42}`,
		"trailing":   `{"workflow_id":"a"} {"x":1}`,
		"array":      `[1,2]`,
	} {
		r := do(t, srv, "POST", "/v1/workflows", body)
		require.Equal(t, 400, r.status, name)
		require.Equal(t, CodeInvalidRequest, r.errCode(t), name)
	}
	r := do(t, srv, "POST", "/v1/instances", "")
	require.Equal(t, 400, r.status)
	require.Contains(t, string(r.body), "empty")
	require.Empty(t, f.Last().Method)
}

func TestBodyLimit(t *testing.T) {
	f := &fakeService{inst: sampleInstance()}
	srv := newTestServer(t, f, Options{})
	big := `{"workflow_id":"wf","created_by":"u","entity_context":{"blob":"` + strings.Repeat("a", 1<<20) + `"}}`
	r := do(t, srv, "POST", "/v1/instances", big)
	require.Equal(t, 400, r.status)
	require.Equal(t, CodeInvalidRequest, r.errCode(t))
	require.Contains(t, string(r.body), "exceeds")
	require.Empty(t, f.Last().Method)

	small := `{"workflow_id":"wf","created_by":"u","entity_context":{"blob":"` + strings.Repeat("a", 1000) + `"}}`
	require.Equal(t, 201, do(t, srv, "POST", "/v1/instances", small).status)

	srv2 := newTestServer(t, f, Options{MaxBodyBytes: 100})
	require.Equal(t, 400, do(t, srv2, "POST", "/v1/instances", small).status)
}

// --- middleware ---

func TestAuth(t *testing.T) {
	f := &fakeService{inst: sampleInstance()}
	srv := newTestServer(t, f, Options{APIToken: "s3cret"})
	cases := []struct {
		header string
		status int
	}{
		{"", 401},
		{"Bearer wrong", 401},
		{"Basic s3cret", 401},
		{"s3cret", 401},
		{"Bearer s3cret", 200},
	}
	for _, tc := range cases {
		var r resp
		if tc.header == "" {
			r = do(t, srv, "GET", "/v1/instances/inst_1", "")
		} else {
			r = do(t, srv, "GET", "/v1/instances/inst_1", "", "Authorization", tc.header)
		}
		require.Equal(t, tc.status, r.status, tc.header)
		if tc.status == 401 {
			require.Equal(t, CodeUnauthorized, r.errCode(t))
			require.NotEmpty(t, r.header.Get("WWW-Authenticate"))
		}
	}
	// Health endpoints are not protected.
	require.Equal(t, 200, do(t, srv, "GET", "/healthz", "").status)
	require.Equal(t, 200, do(t, srv, "GET", "/readyz", "").status)

	// Auth off: no header needed.
	srv2 := newTestServer(t, f, Options{})
	require.Equal(t, 200, do(t, srv2, "GET", "/v1/instances/inst_1", "").status)
}

func TestRequireTenant(t *testing.T) {
	f := &fakeService{inst: sampleInstance()}
	srv := newTestServer(t, f, Options{RequireTenant: true})
	r := do(t, srv, "GET", "/v1/instances/inst_1", "")
	require.Equal(t, 400, r.status)
	require.Equal(t, CodeInvalidRequest, r.errCode(t))
	require.Contains(t, string(r.body), "X-Tenant-ID")

	r = do(t, srv, "GET", "/v1/instances/inst_1", "", "X-Tenant-ID", "acme")
	require.Equal(t, 200, r.status)
	require.Equal(t, "acme", f.Last().TenantID)

	require.Equal(t, 200, do(t, srv, "GET", "/healthz", "").status)

	// Optional tenant: absent => "".
	srv2 := newTestServer(t, f, Options{})
	require.Equal(t, 200, do(t, srv2, "GET", "/v1/instances/inst_1", "").status)
	require.Equal(t, "", f.Last().TenantID)
}

func TestAuthCheckedBeforeTenant(t *testing.T) {
	srv := newTestServer(t, &fakeService{}, Options{APIToken: "tok", RequireTenant: true})
	r := do(t, srv, "GET", "/v1/instances/inst_1", "")
	require.Equal(t, 401, r.status)
}

func TestCORS(t *testing.T) {
	f := &fakeService{inst: sampleInstance()}
	srv := newTestServer(t, f, Options{APIToken: "tok", CORSAllowedOrigins: []string{"http://localhost:5173"}})

	// Preflight from allowed origin: 204 without auth.
	r := do(t, srv, "OPTIONS", "/v1/workflows", "", "Origin", "http://localhost:5173",
		"Access-Control-Request-Method", "POST", "Access-Control-Request-Headers", "authorization,content-type,x-tenant-id")
	require.Equal(t, 204, r.status)
	require.Equal(t, "http://localhost:5173", r.header.Get("Access-Control-Allow-Origin"))
	require.Equal(t, "Authorization, Content-Type, X-Tenant-ID", r.header.Get("Access-Control-Allow-Headers"))
	require.Contains(t, r.header.Get("Access-Control-Allow-Methods"), "POST")
	require.Contains(t, r.header.Values("Vary"), "Origin")

	// Preflight from another origin: no allow headers.
	r = do(t, srv, "OPTIONS", "/v1/workflows", "", "Origin", "http://evil.test", "Access-Control-Request-Method", "POST")
	require.Equal(t, 204, r.status)
	require.Empty(t, r.header.Get("Access-Control-Allow-Origin"))

	// Actual request from allowed origin carries the allow-origin header.
	r = do(t, srv, "GET", "/v1/instances/inst_1", "", "Origin", "http://localhost:5173", "Authorization", "Bearer tok")
	require.Equal(t, 200, r.status)
	require.Equal(t, "http://localhost:5173", r.header.Get("Access-Control-Allow-Origin"))
	require.Equal(t, "Location", r.header.Get("Access-Control-Expose-Headers"))

	// Errors carry CORS headers too (so the browser can read them).
	r = do(t, srv, "GET", "/v1/instances/inst_1", "", "Origin", "http://localhost:5173")
	require.Equal(t, 401, r.status)
	require.Equal(t, "http://localhost:5173", r.header.Get("Access-Control-Allow-Origin"))

	// Wildcard.
	srv2 := newTestServer(t, f, Options{CORSAllowedOrigins: []string{"*"}})
	r = do(t, srv2, "OPTIONS", "/v1/instances", "", "Origin", "http://anything.test", "Access-Control-Request-Method", "POST")
	require.Equal(t, 204, r.status)
	require.Equal(t, "*", r.header.Get("Access-Control-Allow-Origin"))

	// No Origin header: no CORS headers.
	r = do(t, srv2, "GET", "/healthz", "")
	require.Empty(t, r.header.Get("Access-Control-Allow-Origin"))
}

func TestUnknownRouteAndMethod(t *testing.T) {
	srv := newTestServer(t, &fakeService{}, Options{})
	for _, tc := range [][2]string{{"GET", "/v1/nope"}, {"DELETE", "/v1/instances/inst_1"}, {"GET", "/"}} {
		r := do(t, srv, tc[0], tc[1], "")
		require.Equal(t, 404, r.status, tc)
		require.Equal(t, CodeNotFound, r.errCode(t))
	}
}

func TestPanicRecovery(t *testing.T) {
	srv := newTestServer(t, &fakeService{panicOn: "GetInstance"}, Options{})
	r := do(t, srv, "GET", "/v1/instances/inst_1", "")
	require.Equal(t, 500, r.status)
	require.Equal(t, CodeInternal, r.errCode(t))
	// Server keeps serving.
	require.Equal(t, 200, do(t, srv, "GET", "/healthz", "").status)
}

func TestRequestLogging(t *testing.T) {
	var buf safeBuffer
	log := slog.New(slog.NewJSONHandler(&buf, nil))
	srv := newTestServer(t, &fakeService{inst: sampleInstance()}, Options{Logger: log})
	do(t, srv, "GET", "/v1/instances/inst_1?x=secret", "")
	out := buf.String()
	require.Contains(t, out, `"msg":"http request"`)
	require.Contains(t, out, `"method":"GET"`)
	require.Contains(t, out, `"path":"/v1/instances/inst_1"`)
	require.Contains(t, out, `"status":200`)
	require.Contains(t, out, `"duration_ms"`)
	require.NotContains(t, out, "secret")
}
