//go:build e2e

package e2e

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/faizulg/workflow-engine/internal/domain"
	"github.com/faizulg/workflow-engine/internal/engine"
)

// client is a thin JSON client for the REST API (PLAN §2.10). It remembers every instance it
// created so the webhook scenario can reconcile deliveries against the audit trails.
type client struct {
	base  string
	token string
	hc    *http.Client

	mu        sync.Mutex
	instances []string
}

func newClient(base, token string) *client {
	return &client{base: base, token: token, hc: &http.Client{Timeout: 30 * time.Second}}
}

type reqOpt func(*http.Request)

func withTenant(tenant string) reqOpt {
	return func(r *http.Request) { r.Header.Set("X-Tenant-ID", tenant) }
}

func withAuth(value string) reqOpt { // "" removes the header
	return func(r *http.Request) {
		if value == "" {
			r.Header.Del("Authorization")
		} else {
			r.Header.Set("Authorization", value)
		}
	}
}

type response struct {
	Status int
	Header http.Header
	Body   []byte
}

func (r response) String() string {
	return fmt.Sprintf("HTTP %d %s", r.Status, bytes.TrimSpace(r.Body))
}

type apiError struct {
	Error struct {
		Code    string            `json:"code"`
		Message string            `json:"message"`
		Details []json.RawMessage `json:"details"`
	} `json:"error"`
}

// call is goroutine-safe and never touches *testing.T. body may be nil, []byte (sent raw) or any
// JSON-marshalable value.
func (c *client) call(method, path string, body any, opts ...reqOpt) (response, error) {
	var rd io.Reader
	switch b := body.(type) {
	case nil:
	case []byte:
		rd = bytes.NewReader(b)
	default:
		raw, err := json.Marshal(b)
		if err != nil {
			return response{}, err
		}
		rd = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, c.base+path, rd)
	if err != nil {
		return response{}, err
	}
	if rd != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	for _, o := range opts {
		o(req)
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return response{}, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return response{}, err
	}
	return response{Status: resp.StatusCode, Header: resp.Header, Body: raw}, nil
}

func (c *client) do(t *testing.T, method, path string, body any, opts ...reqOpt) response {
	t.Helper()
	r, err := c.call(method, path, body, opts...)
	require.NoError(t, err, "%s %s", method, path)
	return r
}

// expect asserts the status and decodes the body into out (when non-nil).
func expect(t *testing.T, r response, status int, out any) {
	t.Helper()
	require.Equal(t, status, r.Status, "unexpected response: %s", r)
	if out != nil {
		require.NoError(t, json.Unmarshal(r.Body, out), "decode %s", r)
	}
}

// expectError asserts a non-2xx status with the given error code and returns the error body.
func expectError(t *testing.T, r response, status int, code string) apiError {
	t.Helper()
	require.Equal(t, status, r.Status, "unexpected response: %s", r)
	var e apiError
	require.NoError(t, json.Unmarshal(r.Body, &e), "decode error body %s", r)
	require.Equal(t, code, e.Error.Code, "unexpected error code: %s", r)
	require.NotEmpty(t, e.Error.Message)
	return e
}

// ---- typed helpers ----

func (c *client) createWorkflow(t *testing.T, def domain.WorkflowDefinition, opts ...reqOpt) domain.WorkflowDefinition {
	t.Helper()
	var out domain.WorkflowDefinition
	r := c.do(t, http.MethodPost, "/v1/workflows", def, opts...)
	expect(t, r, http.StatusCreated, &out)
	require.Equal(t, 1, out.Version)
	require.Equal(t, "/v1/workflows/"+def.WorkflowID+"/versions/1", r.Header.Get("Location"))
	return out
}

func (c *client) publishVersion(t *testing.T, def domain.WorkflowDefinition, opts ...reqOpt) domain.WorkflowDefinition {
	t.Helper()
	var out domain.WorkflowDefinition
	r := c.do(t, http.MethodPost, "/v1/workflows/"+def.WorkflowID+"/versions", def, opts...)
	expect(t, r, http.StatusCreated, &out)
	require.Equal(t, fmt.Sprintf("/v1/workflows/%s/versions/%d", def.WorkflowID, out.Version), r.Header.Get("Location"))
	return out
}

func (c *client) createInstance(t *testing.T, req engine.CreateInstanceRequest, opts ...reqOpt) domain.WorkflowInstance {
	t.Helper()
	var out domain.WorkflowInstance
	r := c.do(t, http.MethodPost, "/v1/instances", req, opts...)
	expect(t, r, http.StatusCreated, &out)
	require.NotEmpty(t, out.InstanceID)
	require.Equal(t, "/v1/instances/"+out.InstanceID, r.Header.Get("Location"))
	c.mu.Lock()
	c.instances = append(c.instances, out.InstanceID)
	c.mu.Unlock()
	return out
}

func (c *client) createdInstances() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.instances...)
}

func (c *client) getInstance(t *testing.T, id string, opts ...reqOpt) domain.WorkflowInstance {
	t.Helper()
	var out domain.WorkflowInstance
	expect(t, c.do(t, http.MethodGet, "/v1/instances/"+id, nil, opts...), http.StatusOK, &out)
	return out
}

func transitionPath(instanceID, transitionID string) string {
	return "/v1/instances/" + instanceID + "/transitions/" + transitionID
}

// exec executes a transition and returns the raw response (callers assert success or error).
func (c *client) exec(t *testing.T, instanceID, transitionID string, req engine.ExecuteTransitionRequest, opts ...reqOpt) response {
	t.Helper()
	return c.do(t, http.MethodPost, transitionPath(instanceID, transitionID), req, opts...)
}

// execOK executes a transition, asserts 200 and the expected outcome.
func (c *client) execOK(t *testing.T, instanceID, transitionID string, req engine.ExecuteTransitionRequest, want engine.Outcome) engine.ExecuteTransitionResult {
	t.Helper()
	var out engine.ExecuteTransitionResult
	expect(t, c.exec(t, instanceID, transitionID, req), http.StatusOK, &out)
	require.Equal(t, want, out.Outcome)
	return out
}

// available calls the GET variant; roles are sent comma-separated.
func (c *client) available(t *testing.T, instanceID string, a engine.Actor, opts ...reqOpt) engine.AvailableTransitionsResult {
	t.Helper()
	q := url.Values{"actor_id": {a.ID}}
	if len(a.Roles) > 0 {
		q.Set("roles", strings.Join(a.Roles, ","))
	}
	var out engine.AvailableTransitionsResult
	expect(t, c.do(t, http.MethodGet, "/v1/instances/"+instanceID+"/available-transitions?"+q.Encode(), nil, opts...), http.StatusOK, &out)
	require.NotNil(t, out.Items, "items must be a non-null array")
	return out
}

func (c *client) audit(t *testing.T, instanceID string, opts ...reqOpt) []domain.AuditEntry {
	t.Helper()
	var out struct {
		Items []domain.AuditEntry `json:"items"`
	}
	expect(t, c.do(t, http.MethodGet, "/v1/instances/"+instanceID+"/audit", nil, opts...), http.StatusOK, &out)
	require.NotNil(t, out.Items)
	return out.Items
}

func ids(items []engine.AvailableTransition) []string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, it.ID)
	}
	return out
}

func findAvailable(items []engine.AvailableTransition, id string) (engine.AvailableTransition, bool) {
	for _, it := range items {
		if it.ID == id {
			return it, true
		}
	}
	return engine.AvailableTransition{}, false
}

func auditActions(entries []domain.AuditEntry) []string {
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.Action)
	}
	return out
}

func votesInRound(votes []domain.ApprovalVote, roundKey string) []domain.ApprovalVote {
	var out []domain.ApprovalVote
	for _, v := range votes {
		if v.RoundKey == roundKey {
			out = append(out, v)
		}
	}
	return out
}

// eventually polls cond until it returns true or the deadline passes. cond returns a
// description of the current state for the failure message.
func eventually(t *testing.T, timeout time.Duration, cond func() (bool, string)) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var last string
	for {
		ok, state := cond()
		if ok {
			return
		}
		last = state
		if time.Now().After(deadline) {
			t.Fatalf("condition not met within %s: %s", timeout, last)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
