package engine

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/faizulg/workflow-engine/internal/definition"
	"github.com/faizulg/workflow-engine/internal/domain"
	"github.com/faizulg/workflow-engine/internal/ports"
	"github.com/faizulg/workflow-engine/internal/rules"
)

func TestCreateWorkflow(t *testing.T) {
	h := newHarness(t)
	in := testDef("wf", domain.ApprovalConfig{}, "")
	in.Version = 42
	out, err := h.eng.CreateWorkflow(bg, "t1", in)
	require.NoError(t, err)
	require.Equal(t, 1, out.Version)
	require.Equal(t, "t1", out.TenantID)
	require.Equal(t, time.UTC, out.CreatedAt.Location())
	require.Zero(t, out.CreatedAt.Nanosecond()%int(time.Millisecond))

	stored, err := h.store.GetDefinition(bg, "wf", 1)
	require.NoError(t, err)
	require.Equal(t, "t1", stored.TenantID)

	_, err = h.eng.CreateWorkflow(bg, "t1", in)
	require.ErrorIs(t, err, ports.ErrAlreadyExists)
}

func TestCreateWorkflowTenantRules(t *testing.T) {
	tests := []struct {
		name, caller, body, wantTenant string
		wantErr                        error
	}{
		{"no tenants", "", "", "", nil},
		{"body tenant only", "", "b", "b", nil},
		{"caller only", "c", "", "c", nil},
		{"equal", "c", "c", "c", nil},
		{"mismatch", "c", "b", "", ErrInvalidRequest},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			d := testDef("wf", domain.ApprovalConfig{}, "")
			d.TenantID = tc.body
			out, err := h.eng.CreateWorkflow(bg, tc.caller, d)
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.wantTenant, out.TenantID)
		})
	}
}

func TestPublishVersion(t *testing.T) {
	h := newHarness(t)
	h.mustCreateWF("t1", testDef("wf", domain.ApprovalConfig{}, ""))

	d2 := testDef("", domain.ApprovalConfig{}, "")
	out, err := h.eng.PublishVersion(bg, "t1", "wf", d2)
	require.NoError(t, err)
	require.Equal(t, 2, out.Version)
	require.Equal(t, "wf", out.WorkflowID)
	require.Equal(t, "t1", out.TenantID)

	// single-tenant caller can publish too; tenant inherited from latest.
	out, err = h.eng.PublishVersion(bg, "", "wf", testDef("wf", domain.ApprovalConfig{}, ""))
	require.NoError(t, err)
	require.Equal(t, 3, out.Version)
	require.Equal(t, "t1", out.TenantID)

	latest, err := h.eng.GetDefinition(bg, "t1", "wf", 0)
	require.NoError(t, err)
	require.Equal(t, 3, latest.Version)
	v1, err := h.eng.GetDefinition(bg, "t1", "wf", 1)
	require.NoError(t, err)
	require.Equal(t, 1, v1.Version)
}

func TestPublishVersionErrors(t *testing.T) {
	h := newHarness(t)
	h.mustCreateWF("t1", testDef("wf", domain.ApprovalConfig{}, ""))

	_, err := h.eng.PublishVersion(bg, "t1", "wf", testDef("other", domain.ApprovalConfig{}, ""))
	require.ErrorIs(t, err, ErrInvalidRequest)

	_, err = h.eng.PublishVersion(bg, "t1", "", testDef("", domain.ApprovalConfig{}, ""))
	require.ErrorIs(t, err, ErrInvalidRequest)

	_, err = h.eng.PublishVersion(bg, "t1", "missing", testDef("missing", domain.ApprovalConfig{}, ""))
	require.ErrorIs(t, err, ports.ErrNotFound)

	_, err = h.eng.PublishVersion(bg, "t2", "wf", testDef("wf", domain.ApprovalConfig{}, ""))
	require.ErrorIs(t, err, ports.ErrNotFound)

	d := testDef("wf", domain.ApprovalConfig{}, "")
	d.TenantID = "t2"
	_, err = h.eng.PublishVersion(bg, "", "wf", d)
	require.ErrorIs(t, err, ErrInvalidRequest)
}

func TestPublishVersionRetriesOnAlreadyExists(t *testing.T) {
	tests := []struct {
		dups    int64
		wantErr bool
	}{{0, false}, {1, false}, {3, false}, {4, true}}
	for _, tc := range tests {
		h := newHarness(t)
		h.mustCreateWF("", testDef("wf", domain.ApprovalConfig{}, ""))
		h.store.createDefDups.Store(tc.dups)
		out, err := h.eng.PublishVersion(bg, "", "wf", testDef("wf", domain.ApprovalConfig{}, ""))
		if tc.wantErr {
			require.ErrorIs(t, err, ports.ErrAlreadyExists, "dups=%d", tc.dups)
			continue
		}
		require.NoError(t, err, "dups=%d", tc.dups)
		require.Equal(t, 2, out.Version)
	}
}

func TestGetDefinitionTenantAndErrors(t *testing.T) {
	h := newHarness(t)
	h.mustCreateWF("t1", testDef("wf", domain.ApprovalConfig{}, ""))
	_, err := h.eng.GetDefinition(bg, "t2", "wf", 0)
	require.ErrorIs(t, err, ports.ErrNotFound)
	_, err = h.eng.GetDefinition(bg, "", "wf", 1)
	require.NoError(t, err)
	_, err = h.eng.GetDefinition(bg, "t1", "wf", 9)
	require.ErrorIs(t, err, ports.ErrNotFound)
	_, err = h.eng.GetDefinition(bg, "t1", "wf", -1)
	require.ErrorIs(t, err, ErrInvalidRequest)
}

func TestValidateDefinitionAndExpression(t *testing.T) {
	h := newHarness(t)
	res := h.eng.ValidateDefinition(bg, testDef("wf", domain.ApprovalConfig{}, ""))
	require.True(t, res.Valid())
	require.NotNil(t, res.Issues)

	require.NoError(t, h.eng.ValidateExpression(bg, "doc.x == true"))
	err := h.eng.ValidateExpression(bg, "bad syntax")
	var ce *rules.CompileError
	require.True(t, errors.As(err, &ce))
	require.ErrorIs(t, err, rules.ErrCompile)
}

func TestNewDefaults(t *testing.T) {
	e := New(newFakeStore(), &fakeEvaluator{}, Options{})
	require.Equal(t, defaultMaxRetries, e.opts.MaxRetries)
	require.Equal(t, defaultRetryBaseDelay, e.opts.RetryBaseDelay)
	require.Equal(t, domain.DefaultOutboxMaxAttempts, e.opts.OutboxMaxAttempts)
	require.NotNil(t, e.opts.Clock)
	require.NotNil(t, e.opts.NewID)
	require.NotNil(t, e.log)
	require.Equal(t, time.UTC, e.now().Location())
	require.Regexp(t, `^msg_[0-9a-f-]{36}$`, e.opts.NewID("msg"))
}

func TestCreateAndPublishRejectInvalidDefinition(t *testing.T) {
	h := newHarness(t)
	bad := testDef("wf", domain.ApprovalConfig{Required: true, Strategy: domain.ApprovalAll}, "")
	_, err := h.eng.CreateWorkflow(bg, "", bad)
	require.ErrorIs(t, err, definition.ErrInvalidDefinition)
	var ve *definition.ValidationError
	require.ErrorAs(t, err, &ve)
	require.NotEmpty(t, ve.Issues)
	_, err = h.store.GetLatestDefinition(bg, "wf")
	require.ErrorIs(t, err, ports.ErrNotFound, "nothing persisted")

	h.mustCreateWF("", testDef("wf", domain.ApprovalConfig{}, ""))
	_, err = h.eng.PublishVersion(bg, "", "wf", testDef("wf", domain.ApprovalConfig{}, "bad syntax"))
	require.ErrorIs(t, err, definition.ErrInvalidDefinition)

	res := h.eng.ValidateDefinition(bg, bad)
	require.False(t, res.Valid())
}
