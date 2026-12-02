package storetest

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/faizulg/workflow-engine/internal/domain"
	"github.com/faizulg/workflow-engine/internal/ids"
	"github.com/faizulg/workflow-engine/internal/ports"
)

// RunWorkflowStore runs the definition, instance, commit and audit cases.
func RunWorkflowStore(t *testing.T, f Factory) {
	runCases(t, f, []testCase{
		{"Definition/RoundTrip", testDefinitionRoundTrip},
		{"Definition/DuplicateVersion", testDefinitionDuplicateVersion},
		{"Definition/NotFound", testDefinitionNotFound},
		{"Definition/LatestIsMaxVersion", testDefinitionLatestIsMaxVersion},
		{"Definition/ConcurrentSameVersion", testDefinitionConcurrentSameVersion},

		{"Instance/RoundTrip", testInstanceRoundTrip},
		{"Instance/CreateIsAtomic", testInstanceCreateIsAtomic},
		{"Instance/Duplicate", testInstanceDuplicate},
		{"Instance/UnknownDefinition", testInstanceUnknownDefinition},
		{"Instance/GetNotFound", testInstanceGetNotFound},
		{"Instance/ListByEntity", testInstanceListByEntity},

		{"Commit/AdvancesVersion", testCommitAdvancesVersion},
		{"Commit/WithVote", testCommitWithVote},
		{"Commit/StaleVersion", testCommitStaleVersion},
		{"Commit/DuplicateVote", testCommitDuplicateVote},
		{"Commit/SameActorDifferentRound", testCommitSameActorDifferentRound},
		{"Commit/MissingInstance", testCommitMissingInstance},
		{"Commit/MultipleOutboxMessages", testCommitMultipleOutboxMessages},
		{"Commit/ConcurrentSameExpectedVersion", testCommitConcurrentSameExpectedVersion},
		{"Commit/ConcurrentRetryLoop", testCommitConcurrentRetryLoop},

		{"Audit/Ordering", testAuditOrdering},
		{"Audit/UnknownInstance", testAuditUnknownInstance},
	})
}

// ---------------------------------------------------------------------------
// Shared setup

// seed creates a definition plus one instance (with its CREATED audit entry and
// one PENDING outbox message) and returns the definition and stored instance.
func seed(t *testing.T, s ports.Store) (domain.WorkflowDefinition, domain.WorkflowInstance) {
	t.Helper()
	ctx := t.Context()
	def := NewDefinition("wf-seed", 1)
	require.NoError(t, s.CreateDefinition(ctx, def))
	inst := NewInstance(def)
	require.NoError(t, s.CreateInstance(ctx, inst, NewAudit(inst), []domain.OutboxMessage{NewMessage(inst.InstanceID, BaseTime)}))
	got, err := s.GetInstance(ctx, inst.InstanceID)
	require.NoError(t, err)
	return def, got
}

// nextCommit builds a commit against cur that moves it into "review" as
// PENDING_APPROVAL (vote round "review:approve:1:<seq>"), with a fresh audit
// entry and one outbox message, at time at.
func nextCommit(cur domain.WorkflowInstance, at time.Time) ports.TransitionCommit {
	next := cur
	next.CurrentState = "review"
	next.Status = domain.StatusPendingApproval
	next.UpdatedAt = at
	next.Votes = nil
	return ports.TransitionCommit{
		ExpectedVersion: cur.Version,
		Instance:        next,
		Audit: domain.AuditEntry{
			EventID:      ids.New(ids.PrefixEvent),
			InstanceID:   cur.InstanceID,
			WorkflowID:   cur.WorkflowID,
			Version:      cur.WorkflowVersion,
			TransitionID: "approve",
			FromState:    cur.CurrentState,
			ToState:      "review",
			ActorID:      "bob",
			Action:       domain.AuditActionVoteRecorded,
			Outcome:      string(domain.StatusPendingApproval),
			Details:      map[string]any{"approve_count": 1.0},
			OccurredAt:   at,
		},
		Outbox: []domain.OutboxMessage{NewMessage(cur.InstanceID, at)},
	}
}

func roundKey(seq int64) string { return domain.RoundKey("review", "approve", 1, seq) }

func auditCount(t *testing.T, s ports.Store, instanceID string) int {
	t.Helper()
	trail, err := s.GetAuditTrail(t.Context(), instanceID)
	require.NoError(t, err)
	return len(trail)
}

func requireMessageAbsent(t *testing.T, s ports.Store, messageID string) {
	t.Helper()
	_, err := s.GetOutboxMessage(t.Context(), messageID)
	require.ErrorIs(t, err, ports.ErrNotFound, "outbox message %s must not be persisted", messageID)
}

// ---------------------------------------------------------------------------
// Definitions

func testDefinitionRoundTrip(t *testing.T, f Factory) {
	s, ctx := f(t), t.Context()
	def := NewDefinition("wf-roundtrip", 1)
	require.NoError(t, s.CreateDefinition(ctx, def))

	got, err := s.GetDefinition(ctx, "wf-roundtrip", 1)
	require.NoError(t, err)
	requireUTC(t, "definition.created_at", got.CreatedAt)
	require.True(t, def.CreatedAt.Equal(got.CreatedAt))
	requireSame(t, def, got)
	require.Len(t, got.States, len(def.States))
	requireSameMap(t, def.States[1].Meta, got.States[1].Meta)
	require.Len(t, got.Transitions, len(def.Transitions))
	require.Equal(t, def.Transitions[1].ApprovalConfig, got.Transitions[1].ApprovalConfig)
	require.Len(t, got.Transitions[1].PostActions, 2)
	requireSameMap(t, def.Transitions[1].PostActions[0].Config, got.Transitions[1].PostActions[0].Config)

	latest, err := s.GetLatestDefinition(ctx, "wf-roundtrip")
	require.NoError(t, err)
	requireSame(t, def, latest)
}

func testDefinitionDuplicateVersion(t *testing.T, f Factory) {
	s, ctx := f(t), t.Context()
	def := NewDefinition("wf-dup", 1)
	require.NoError(t, s.CreateDefinition(ctx, def))

	other := NewDefinition("wf-dup", 1)
	other.Name = "changed"
	require.ErrorIs(t, s.CreateDefinition(ctx, other), ports.ErrAlreadyExists)

	got, err := s.GetDefinition(ctx, "wf-dup", 1)
	require.NoError(t, err)
	require.Equal(t, def.Name, got.Name, "the original definition must be kept")
}

func testDefinitionNotFound(t *testing.T, f Factory) {
	s, ctx := f(t), t.Context()
	_, err := s.GetDefinition(ctx, "wf-missing", 1)
	require.ErrorIs(t, err, ports.ErrNotFound)
	_, err = s.GetLatestDefinition(ctx, "wf-missing")
	require.ErrorIs(t, err, ports.ErrNotFound)

	require.NoError(t, s.CreateDefinition(ctx, NewDefinition("wf-present", 1)))
	_, err = s.GetDefinition(ctx, "wf-present", 2)
	require.ErrorIs(t, err, ports.ErrNotFound, "unknown version of a known workflow")
}

func testDefinitionLatestIsMaxVersion(t *testing.T, f Factory) {
	s, ctx := f(t), t.Context()
	for _, v := range []int{1, 3, 2} {
		d := NewDefinition("wf-latest", v)
		d.Name = fmt.Sprintf("v%d", v)
		require.NoError(t, s.CreateDefinition(ctx, d))
	}
	require.NoError(t, s.CreateDefinition(ctx, NewDefinition("wf-other", 9)))

	got, err := s.GetLatestDefinition(ctx, "wf-latest")
	require.NoError(t, err)
	require.Equal(t, 3, got.Version)
	require.Equal(t, "v3", got.Name)

	v2, err := s.GetDefinition(ctx, "wf-latest", 2)
	require.NoError(t, err)
	require.Equal(t, "v2", v2.Name)
}

func testDefinitionConcurrentSameVersion(t *testing.T, f Factory) {
	s, ctx := f(t), t.Context()
	const n = 10
	errs := make([]error, n)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			d := NewDefinition("wf-race", 1)
			d.Name = fmt.Sprintf("writer-%d", i)
			errs[i] = s.CreateDefinition(ctx, d)
		}()
	}
	close(start)
	wg.Wait()

	ok, dup := 0, 0
	for _, err := range errs {
		switch {
		case err == nil:
			ok++
		case errors.Is(err, ports.ErrAlreadyExists):
			dup++
		default:
			t.Errorf("unexpected error: %v", err)
		}
	}
	require.Equal(t, 1, ok)
	require.Equal(t, n-1, dup)
	_, err := s.GetDefinition(ctx, "wf-race", 1)
	require.NoError(t, err)
}

// ---------------------------------------------------------------------------
// Instances

func testInstanceRoundTrip(t *testing.T, f Factory) {
	s, ctx := f(t), t.Context()
	def := NewDefinition("wf-inst", 1)
	require.NoError(t, s.CreateDefinition(ctx, def))
	inst := NewInstance(def)
	inst.StateSeq = 4
	require.NoError(t, s.CreateInstance(ctx, inst, NewAudit(inst), nil))

	got, err := s.GetInstance(ctx, inst.InstanceID)
	require.NoError(t, err)
	requireInstanceUTC(t, got)
	require.Empty(t, got.Votes)
	require.Equal(t, int64(1), got.Version)
	require.Equal(t, int64(4), got.StateSeq)
	requireSameInstance(t, inst, got)

	doc, ok := got.EntityContext["doc"].(map[string]any)
	require.True(t, ok, "nested maps must come back as map[string]any, got %T", got.EntityContext["doc"])
	require.Equal(t, 1250.75, doc["amount"])
	_, ok = doc["lines"].([]any)
	require.True(t, ok, "arrays must come back as []any, got %T", doc["lines"])
	require.Contains(t, got.EntityContext, "note")
	require.Nil(t, got.EntityContext["note"])
}

func testInstanceCreateIsAtomic(t *testing.T, f Factory) {
	s, ctx := f(t), t.Context()
	def := NewDefinition("wf-atomic", 1)
	require.NoError(t, s.CreateDefinition(ctx, def))
	inst := NewInstance(def)
	audit := NewAudit(inst)
	msg := NewMessage(inst.InstanceID, BaseTime)
	require.NoError(t, s.CreateInstance(ctx, inst, audit, []domain.OutboxMessage{msg}))

	trail, err := s.GetAuditTrail(ctx, inst.InstanceID)
	require.NoError(t, err)
	require.Len(t, trail, 1)
	requireUTC(t, "audit.occurred_at", trail[0].OccurredAt)
	requireSameMap(t, audit.Details, trail[0].Details)
	requireSame(t, audit, trail[0])

	got, err := s.GetOutboxMessage(ctx, msg.MessageID)
	require.NoError(t, err)
	require.Equal(t, domain.OutboxPending, got.Status)
	requireMessageUTC(t, got)
	requireSameMessage(t, msg, got)
}

func testInstanceDuplicate(t *testing.T, f Factory) {
	s, ctx := f(t), t.Context()
	_, inst := seed(t, s)

	again := inst
	again.Votes = nil
	again.CreatedBy = "mallory"
	audit2 := NewAudit(again)
	msg2 := NewMessage(inst.InstanceID, BaseTime)
	err := s.CreateInstance(ctx, again, audit2, []domain.OutboxMessage{msg2})
	require.ErrorIs(t, err, ports.ErrAlreadyExists)

	require.Equal(t, 1, auditCount(t, s, inst.InstanceID), "second audit entry must not be persisted")
	requireMessageAbsent(t, s, msg2.MessageID)
	got, err := s.GetInstance(ctx, inst.InstanceID)
	require.NoError(t, err)
	require.Equal(t, "alice", got.CreatedBy, "original instance must be untouched")
}

func testInstanceUnknownDefinition(t *testing.T, f Factory) {
	s, ctx := f(t), t.Context()
	require.NoError(t, s.CreateDefinition(ctx, NewDefinition("wf-known", 1)))

	for _, def := range []domain.WorkflowDefinition{NewDefinition("wf-unknown", 1), NewDefinition("wf-known", 2)} {
		inst := NewInstance(def)
		msg := NewMessage(inst.InstanceID, BaseTime)
		err := s.CreateInstance(ctx, inst, NewAudit(inst), []domain.OutboxMessage{msg})
		require.ErrorIs(t, err, ports.ErrNotFound, "%s v%d", def.WorkflowID, def.Version)

		_, err = s.GetInstance(ctx, inst.InstanceID)
		require.ErrorIs(t, err, ports.ErrNotFound)
		require.Equal(t, 0, auditCount(t, s, inst.InstanceID))
		requireMessageAbsent(t, s, msg.MessageID)
	}
}

func testInstanceGetNotFound(t *testing.T, f Factory) {
	s := f(t)
	_, err := s.GetInstance(t.Context(), ids.New(ids.PrefixInstance))
	require.ErrorIs(t, err, ports.ErrNotFound)
}

func testInstanceListByEntity(t *testing.T, f Factory) {
	s, ctx := f(t), t.Context()
	def := NewDefinition("wf-list", 1)
	require.NoError(t, s.CreateDefinition(ctx, def))

	mk := func(entityType, entityID string, created time.Time) domain.WorkflowInstance {
		inst := NewInstance(def)
		inst.EntityType, inst.EntityID = entityType, entityID
		inst.CreatedAt, inst.UpdatedAt = created, created
		require.NoError(t, s.CreateInstance(ctx, inst, NewAudit(inst), nil))
		return inst
	}
	// Inserted out of creation order on purpose.
	c := mk("invoice", "INV-7", At(3*time.Minute))
	a := mk("invoice", "INV-7", At(1*time.Minute))
	_ = mk("invoice", "INV-8", At(2*time.Minute))
	_ = mk("order", "INV-7", At(2*time.Minute))
	b := mk("invoice", "INV-7", At(2*time.Minute))

	got, err := s.ListInstancesByEntity(ctx, "invoice", "INV-7")
	require.NoError(t, err)
	require.Len(t, got, 3)
	require.Equal(t, []string{a.InstanceID, b.InstanceID, c.InstanceID},
		[]string{got[0].InstanceID, got[1].InstanceID, got[2].InstanceID})
	for i, want := range []domain.WorkflowInstance{a, b, c} {
		requireInstanceUTC(t, got[i])
		requireSameInstance(t, want, got[i])
	}

	none, err := s.ListInstancesByEntity(ctx, "invoice", "INV-404")
	require.NoError(t, err)
	require.Empty(t, none)
}

// ---------------------------------------------------------------------------
// CommitTransition

func testCommitAdvancesVersion(t *testing.T, f Factory) {
	s, ctx := f(t), t.Context()
	_, cur := seed(t, s)

	cmd := nextCommit(cur, At(time.Minute))
	cmd.Instance.StateSeq = cur.StateSeq + 1
	cmd.Instance.Status = domain.StatusActive
	cmd.Instance.EntityContext = map[string]any{"doc": map[string]any{"amount": 99.5, "items": []any{"x"}}, "new_key": true}
	// Immutable fields deliberately differ: the store must ignore them.
	cmd.Instance.CreatedBy = "mallory"
	cmd.Instance.WorkflowID = "wf-tampered"
	cmd.Instance.WorkflowVersion = 42
	cmd.Instance.CreatedAt = At(time.Hour)
	cmd.Instance.TenantID = "tenant-z"
	cmd.Instance.EntityType = "other"
	cmd.Instance.EntityID = "OTHER-1"
	cmd.Instance.Version = 777

	res, err := s.CommitTransition(ctx, cmd)
	require.NoError(t, err)

	want := cur
	want.Version = cur.Version + 1
	want.CurrentState = "review"
	want.Status = domain.StatusActive
	want.StateSeq = cur.StateSeq + 1
	want.EntityContext = cmd.Instance.EntityContext
	want.UpdatedAt = At(time.Minute)

	require.Equal(t, cmd.ExpectedVersion+1, res.Version)
	requireInstanceUTC(t, res)
	requireSameInstance(t, want, res)

	got, err := s.GetInstance(ctx, cur.InstanceID)
	require.NoError(t, err)
	requireSameInstance(t, res, got, "CommitTransition result must equal GetInstance")
	require.Equal(t, 2, auditCount(t, s, cur.InstanceID))
	_, err = s.GetOutboxMessage(ctx, cmd.Outbox[0].MessageID)
	require.NoError(t, err)
}

func testCommitWithVote(t *testing.T, f Factory) {
	s, ctx := f(t), t.Context()
	_, cur := seed(t, s)

	// The second vote is cast earlier than the first: ordering is by (voted_at, vote_id),
	// not insertion order. The third ties the first on voted_at and wins on vote_id.
	v1 := NewVote(cur, roundKey(0), "bob", At(10*time.Minute))
	v1.VoteID = "vote_b"
	v1.Comment = ""
	v2 := NewVote(cur, roundKey(0), "carol", At(5*time.Minute))
	v2.VoteID = "vote_c"
	v2.Decision = domain.VoteReject
	v3 := NewVote(cur, roundKey(0), "dave", At(10*time.Minute))
	v3.VoteID = "vote_a"

	for i, v := range []domain.ApprovalVote{v1, v2, v3} {
		cmd := nextCommit(cur, At(time.Duration(i+1)*time.Minute))
		cmd.AppendedVote = &v
		res, err := s.CommitTransition(ctx, cmd)
		require.NoError(t, err)
		require.Len(t, res.Votes, i+1)
		cur = res
	}

	got, err := s.GetInstance(ctx, cur.InstanceID)
	require.NoError(t, err)
	requireInstanceUTC(t, got)
	require.Len(t, got.Votes, 3)
	requireSame(t, []domain.ApprovalVote{v2, v3, v1}, got.Votes)
	require.Equal(t, domain.VoteReject, got.Votes[0].Decision)
	require.Equal(t, []string{"checker", "auditor"}, got.Votes[1].Roles)
	require.Equal(t, int64(4), got.Version)
	requireSameInstance(t, cur, got)
}

func testCommitStaleVersion(t *testing.T, f Factory) {
	s, ctx := f(t), t.Context()
	_, cur := seed(t, s)

	for _, expected := range []int64{cur.Version - 1, cur.Version + 1} {
		cmd := nextCommit(cur, At(time.Minute))
		cmd.ExpectedVersion = expected
		v := NewVote(cur, roundKey(0), "bob", At(time.Minute))
		cmd.AppendedVote = &v
		_, err := s.CommitTransition(ctx, cmd)
		require.ErrorIs(t, err, ports.ErrVersionConflict, "expected version %d", expected)
		requireMessageAbsent(t, s, cmd.Outbox[0].MessageID)
	}

	got, err := s.GetInstance(ctx, cur.InstanceID)
	require.NoError(t, err)
	requireSameInstance(t, cur, got, "instance must be unchanged")
	require.Empty(t, got.Votes)
	require.Equal(t, 1, auditCount(t, s, cur.InstanceID))
}

func testCommitDuplicateVote(t *testing.T, f Factory) {
	s, ctx := f(t), t.Context()
	_, cur := seed(t, s)

	cmd := nextCommit(cur, At(time.Minute))
	v := NewVote(cur, roundKey(0), "bob", At(time.Minute))
	cmd.AppendedVote = &v
	cur, err := s.CommitTransition(ctx, cmd)
	require.NoError(t, err)

	dupCmd := nextCommit(cur, At(2*time.Minute))
	dupCmd.Instance.Status = domain.StatusCompleted
	dup := NewVote(cur, roundKey(0), "bob", At(2*time.Minute)) // fresh vote_id, same (round, actor)
	dupCmd.AppendedVote = &dup
	_, err = s.CommitTransition(ctx, dupCmd)
	require.ErrorIs(t, err, ports.ErrDuplicateVote)

	got, err := s.GetInstance(ctx, cur.InstanceID)
	require.NoError(t, err)
	require.Equal(t, cur.Version, got.Version, "version must be unchanged")
	require.Equal(t, domain.StatusPendingApproval, got.Status)
	require.Len(t, got.Votes, 1)
	require.Equal(t, v.VoteID, got.Votes[0].VoteID)
	require.Equal(t, 2, auditCount(t, s, cur.InstanceID), "audit count must be unchanged")
	requireMessageAbsent(t, s, dupCmd.Outbox[0].MessageID)
}

func testCommitSameActorDifferentRound(t *testing.T, f Factory) {
	s, ctx := f(t), t.Context()
	_, cur := seed(t, s)

	cmd := nextCommit(cur, At(time.Minute))
	v1 := NewVote(cur, roundKey(0), "bob", At(time.Minute))
	cmd.AppendedVote = &v1
	cur, err := s.CommitTransition(ctx, cmd)
	require.NoError(t, err)

	cmd = nextCommit(cur, At(2*time.Minute))
	cmd.Instance.StateSeq = 1
	v2 := NewVote(cur, roundKey(1), "bob", At(2*time.Minute))
	cmd.AppendedVote = &v2
	res, err := s.CommitTransition(ctx, cmd)
	require.NoError(t, err)
	require.Len(t, res.Votes, 2)
	require.Equal(t, int64(3), res.Version)

	// The same actor may also vote on a different transition in the same state.
	cmd = nextCommit(res, At(3*time.Minute))
	v3 := NewVote(res, domain.RoundKey("review", "escalate", 1, 1), "bob", At(3*time.Minute))
	v3.TransitionID = "escalate"
	cmd.AppendedVote = &v3
	res, err = s.CommitTransition(ctx, cmd)
	require.NoError(t, err)
	require.Len(t, res.Votes, 3)
}

func testCommitMissingInstance(t *testing.T, f Factory) {
	s, ctx := f(t), t.Context()
	def := NewDefinition("wf-missing-inst", 1)
	require.NoError(t, s.CreateDefinition(ctx, def))
	ghost := NewInstance(def)

	cmd := nextCommit(ghost, At(time.Minute))
	v := NewVote(ghost, roundKey(0), "bob", At(time.Minute))
	cmd.AppendedVote = &v
	_, err := s.CommitTransition(ctx, cmd)
	require.ErrorIs(t, err, ports.ErrNotFound)

	require.Equal(t, 0, auditCount(t, s, ghost.InstanceID))
	requireMessageAbsent(t, s, cmd.Outbox[0].MessageID)
}

func testCommitMultipleOutboxMessages(t *testing.T, f Factory) {
	s, ctx := f(t), t.Context()
	_, cur := seed(t, s)

	cmd := nextCommit(cur, At(time.Minute))
	m2 := NewMessage(cur.InstanceID, At(2*time.Minute))
	m2.EventType = "invoice.approved"
	m3 := NewMessage(cur.InstanceID, At(3*time.Minute))
	m3.MaxAttempts = 3
	cmd.Outbox = append(cmd.Outbox, m2, m3)
	_, err := s.CommitTransition(ctx, cmd)
	require.NoError(t, err)

	for _, want := range cmd.Outbox {
		got, err := s.GetOutboxMessage(ctx, want.MessageID)
		require.NoError(t, err)
		requireSameMessage(t, want, got)
	}
}

func testCommitConcurrentSameExpectedVersion(t *testing.T, f Factory) {
	s, ctx := f(t), t.Context()
	_, cur := seed(t, s)

	const n = 20
	errs := make([]error, n)
	cmds := make([]ports.TransitionCommit, n)
	for i := range n {
		cmds[i] = nextCommit(cur, At(time.Minute))
		v := NewVote(cur, roundKey(0), fmt.Sprintf("actor-%02d", i), At(time.Minute))
		cmds[i].AppendedVote = &v
	}
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, errs[i] = s.CommitTransition(ctx, cmds[i])
		}()
	}
	close(start)
	wg.Wait()

	ok, conflict, winner := 0, 0, -1
	for i, err := range errs {
		switch {
		case err == nil:
			ok++
			winner = i
		case errors.Is(err, ports.ErrVersionConflict):
			conflict++
		default:
			t.Errorf("goroutine %d: unexpected error: %v", i, err)
		}
	}
	require.Equal(t, 1, ok)
	require.Equal(t, n-1, conflict)
	require.Equal(t, 2, auditCount(t, s, cur.InstanceID))

	got, err := s.GetInstance(ctx, cur.InstanceID)
	require.NoError(t, err)
	require.Equal(t, cur.Version+1, got.Version)
	require.Len(t, got.Votes, 1)
	require.Equal(t, cmds[winner].AppendedVote.VoteID, got.Votes[0].VoteID)
	for i, c := range cmds {
		if i != winner {
			requireMessageAbsent(t, s, c.Outbox[0].MessageID)
		}
	}
}

func testCommitConcurrentRetryLoop(t *testing.T, f Factory) {
	s, ctx := f(t), t.Context()
	_, seeded := seed(t, s)
	id := seeded.InstanceID

	const n = 10
	const maxAttempts = 1000
	errs := make([]error, n)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			actor := fmt.Sprintf("actor-%02d", i)
			for range maxAttempts {
				cur, err := s.GetInstance(ctx, id)
				if err != nil {
					errs[i] = err
					return
				}
				cmd := nextCommit(cur, At(time.Duration(i+1)*time.Second))
				v := NewVote(cur, roundKey(0), actor, At(time.Duration(i+1)*time.Second))
				cmd.AppendedVote = &v
				_, err = s.CommitTransition(ctx, cmd)
				if errors.Is(err, ports.ErrVersionConflict) {
					continue
				}
				errs[i] = err
				return
			}
			errs[i] = fmt.Errorf("%s: gave up after %d conflicts", actor, maxAttempts)
		}()
	}
	close(start)
	wg.Wait()
	for i, err := range errs {
		require.NoError(t, err, "goroutine %d", i)
	}

	got, err := s.GetInstance(ctx, id)
	require.NoError(t, err)
	require.Equal(t, int64(n+1), got.Version)
	require.Len(t, got.Votes, n)
	actors := map[string]bool{}
	for _, v := range got.Votes {
		actors[v.ActorID] = true
	}
	require.Len(t, actors, n, "one vote per actor")
	require.Equal(t, n+1, auditCount(t, s, id))
}

// ---------------------------------------------------------------------------
// Audit

func testAuditOrdering(t *testing.T, f Factory) {
	s, ctx := f(t), t.Context()
	def := NewDefinition("wf-audit", 1)
	require.NoError(t, s.CreateDefinition(ctx, def))
	inst := NewInstance(def)
	created := NewAudit(inst)
	created.EventID = "evt_0"
	require.NoError(t, s.CreateInstance(ctx, inst, created, nil))

	cur, err := s.GetInstance(ctx, inst.InstanceID)
	require.NoError(t, err)
	// Commit order: evt_c @t1, evt_b @t1 (tie, smaller id), evt_a @t2.
	commits := []struct {
		id string
		at time.Time
	}{{"evt_c", At(time.Minute)}, {"evt_b", At(time.Minute)}, {"evt_a", At(2 * time.Minute)}}
	audits := map[string]domain.AuditEntry{"evt_0": created}
	for _, c := range commits {
		cmd := nextCommit(cur, c.at)
		cmd.Audit.EventID = c.id
		cur, err = s.CommitTransition(ctx, cmd)
		require.NoError(t, err)
		audits[c.id] = cmd.Audit
	}

	trail, err := s.GetAuditTrail(ctx, inst.InstanceID)
	require.NoError(t, err)
	require.Len(t, trail, 4)
	order := make([]string, len(trail))
	for i, e := range trail {
		order[i] = e.EventID
		requireUTC(t, "audit.occurred_at", e.OccurredAt)
		requireSameMap(t, audits[e.EventID].Details, e.Details)
		requireSame(t, audits[e.EventID], e)
	}
	require.Equal(t, []string{"evt_0", "evt_b", "evt_c", "evt_a"}, order)
}

func testAuditUnknownInstance(t *testing.T, f Factory) {
	s := f(t)
	trail, err := s.GetAuditTrail(t.Context(), ids.New(ids.PrefixInstance))
	require.NoError(t, err)
	require.Empty(t, trail)
}
