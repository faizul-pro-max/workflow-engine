// Package memory provides an in-process implementation of ports.Store.
//
// It is intended for tests, demos and the DB_DRIVER=memory server mode. All
// state lives behind a single sync.Mutex and every value crossing the API
// boundary is deep-copied, so callers can never alias stored data.
package memory

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/faizulg/workflow-engine/internal/domain"
	"github.com/faizulg/workflow-engine/internal/ports"
)

// Store is an in-memory ports.Store.
type Store struct {
	mu sync.Mutex

	defs      map[string]map[int]domain.WorkflowDefinition // workflow_id -> version -> def
	instances map[string]domain.WorkflowInstance           // instance_id -> instance (Votes always nil)
	votes     map[string][]domain.ApprovalVote             // instance_id -> votes
	voteKeys  map[voteKey]struct{}                         // unique (instance, round, actor)
	voteIDs   map[string]struct{}                          // unique vote_id
	audit     map[string][]domain.AuditEntry               // instance_id -> entries
	auditIDs  map[string]struct{}                          // unique event_id
	outbox    map[string]domain.OutboxMessage              // message_id -> message
}

type voteKey struct {
	instanceID string
	roundKey   string
	actorID    string
}

var _ ports.Store = (*Store)(nil)

// New returns an empty, ready-to-use store.
func New() *Store {
	return &Store{
		defs:      map[string]map[int]domain.WorkflowDefinition{},
		instances: map[string]domain.WorkflowInstance{},
		votes:     map[string][]domain.ApprovalVote{},
		voteKeys:  map[voteKey]struct{}{},
		voteIDs:   map[string]struct{}{},
		audit:     map[string][]domain.AuditEntry{},
		auditIDs:  map[string]struct{}{},
		outbox:    map[string]domain.OutboxMessage{},
	}
}

// Init is a no-op.
func (s *Store) Init(context.Context) error { return nil }

// Ping is a no-op.
func (s *Store) Ping(context.Context) error { return nil }

// Close is a no-op.
func (s *Store) Close(context.Context) error { return nil }

// ---------------------------------------------------------------------------
// Definitions

func (s *Store) CreateDefinition(ctx context.Context, def domain.WorkflowDefinition) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c, err := cloneDefinition(def)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	byVersion := s.defs[def.WorkflowID]
	if _, ok := byVersion[def.Version]; ok {
		return fmt.Errorf("definition %s v%d: %w", def.WorkflowID, def.Version, ports.ErrAlreadyExists)
	}
	if byVersion == nil {
		byVersion = map[int]domain.WorkflowDefinition{}
		s.defs[def.WorkflowID] = byVersion
	}
	byVersion[def.Version] = c
	return nil
}

func (s *Store) GetDefinition(ctx context.Context, workflowID string, version int) (domain.WorkflowDefinition, error) {
	if err := ctx.Err(); err != nil {
		return domain.WorkflowDefinition{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.defs[workflowID][version]
	if !ok {
		return domain.WorkflowDefinition{}, fmt.Errorf("definition %s v%d: %w", workflowID, version, ports.ErrNotFound)
	}
	return mustCloneDefinition(d), nil
}

func (s *Store) GetLatestDefinition(ctx context.Context, workflowID string) (domain.WorkflowDefinition, error) {
	if err := ctx.Err(); err != nil {
		return domain.WorkflowDefinition{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	byVersion := s.defs[workflowID]
	if len(byVersion) == 0 {
		return domain.WorkflowDefinition{}, fmt.Errorf("definition %s: %w", workflowID, ports.ErrNotFound)
	}
	best, first := 0, true
	for v := range byVersion {
		if first || v > best {
			best, first = v, false
		}
	}
	return mustCloneDefinition(byVersion[best]), nil
}

// ---------------------------------------------------------------------------
// Instances

func (s *Store) CreateInstance(ctx context.Context, inst domain.WorkflowInstance, audit domain.AuditEntry, outbox []domain.OutboxMessage) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	ci, err := cloneInstance(inst)
	if err != nil {
		return err
	}
	ci.Votes = nil // votes are only ever appended through CommitTransition
	ca, err := cloneAudit(audit)
	if err != nil {
		return err
	}
	co := make([]domain.OutboxMessage, len(outbox))
	for i, m := range outbox {
		co[i] = cloneMessage(m)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	// Validate everything before mutating, so nothing is persisted on error.
	if _, ok := s.instances[inst.InstanceID]; ok {
		return fmt.Errorf("instance %s: %w", inst.InstanceID, ports.ErrAlreadyExists)
	}
	if _, ok := s.defs[inst.WorkflowID][inst.WorkflowVersion]; !ok {
		return fmt.Errorf("definition %s v%d: %w", inst.WorkflowID, inst.WorkflowVersion, ports.ErrNotFound)
	}
	if err := s.checkAuditAndOutbox(ca, co); err != nil {
		return err
	}

	s.instances[ci.InstanceID] = ci
	s.insertAuditAndOutbox(ci.InstanceID, ca, co)
	return nil
}

func (s *Store) GetInstance(ctx context.Context, instanceID string) (domain.WorkflowInstance, error) {
	if err := ctx.Err(); err != nil {
		return domain.WorkflowInstance{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.getInstanceLocked(instanceID)
}

func (s *Store) getInstanceLocked(instanceID string) (domain.WorkflowInstance, error) {
	inst, ok := s.instances[instanceID]
	if !ok {
		return domain.WorkflowInstance{}, fmt.Errorf("instance %s: %w", instanceID, ports.ErrNotFound)
	}
	out := mustCloneInstance(inst)
	if vs := s.votes[instanceID]; len(vs) > 0 {
		out.Votes = make([]domain.ApprovalVote, len(vs))
		for i, v := range vs {
			out.Votes[i] = cloneVote(v)
		}
		sort.SliceStable(out.Votes, func(i, j int) bool {
			a, b := out.Votes[i], out.Votes[j]
			if !a.VotedAt.Equal(b.VotedAt) {
				return a.VotedAt.Before(b.VotedAt)
			}
			return a.VoteID < b.VoteID
		})
	}
	return out, nil
}

func (s *Store) ListInstancesByEntity(ctx context.Context, entityType, entityID string) ([]domain.WorkflowInstance, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []domain.WorkflowInstance{}
	for id, inst := range s.instances {
		if inst.EntityType != entityType || inst.EntityID != entityID {
			continue
		}
		full, err := s.getInstanceLocked(id)
		if err != nil {
			return nil, err
		}
		out = append(out, full)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if !a.CreatedAt.Equal(b.CreatedAt) {
			return a.CreatedAt.Before(b.CreatedAt)
		}
		return a.InstanceID < b.InstanceID
	})
	return out, nil
}

func (s *Store) GetAuditTrail(ctx context.Context, instanceID string) ([]domain.AuditEntry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	entries := s.audit[instanceID]
	out := make([]domain.AuditEntry, len(entries))
	for i, e := range entries {
		out[i] = mustCloneAudit(e)
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if !a.OccurredAt.Equal(b.OccurredAt) {
			return a.OccurredAt.Before(b.OccurredAt)
		}
		return a.EventID < b.EventID
	})
	return out, nil
}

func (s *Store) CommitTransition(ctx context.Context, cmd ports.TransitionCommit) (domain.WorkflowInstance, error) {
	if err := ctx.Err(); err != nil {
		return domain.WorkflowInstance{}, err
	}
	instanceID := cmd.Instance.InstanceID
	newCtx, err := cloneMap(cmd.Instance.EntityContext)
	if err != nil {
		return domain.WorkflowInstance{}, err
	}
	var vote *domain.ApprovalVote
	if cmd.AppendedVote != nil {
		v := cloneVote(*cmd.AppendedVote)
		vote = &v
	}
	ca, err := cloneAudit(cmd.Audit)
	if err != nil {
		return domain.WorkflowInstance{}, err
	}
	co := make([]domain.OutboxMessage, len(cmd.Outbox))
	for i, m := range cmd.Outbox {
		co[i] = cloneMessage(m)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	// Validate everything before mutating.
	cur, ok := s.instances[instanceID]
	if !ok {
		return domain.WorkflowInstance{}, fmt.Errorf("instance %s: %w", instanceID, ports.ErrNotFound)
	}
	if cur.Version != cmd.ExpectedVersion {
		return domain.WorkflowInstance{}, fmt.Errorf("instance %s: stored version %d, expected %d: %w",
			instanceID, cur.Version, cmd.ExpectedVersion, ports.ErrVersionConflict)
	}
	var vk voteKey
	if vote != nil {
		vk = voteKey{instanceID: instanceID, roundKey: vote.RoundKey, actorID: vote.ActorID}
		if _, dup := s.voteKeys[vk]; dup {
			return domain.WorkflowInstance{}, fmt.Errorf("instance %s round %s actor %s: %w",
				instanceID, vote.RoundKey, vote.ActorID, ports.ErrDuplicateVote)
		}
		if _, dup := s.voteIDs[vote.VoteID]; dup {
			return domain.WorkflowInstance{}, fmt.Errorf("vote %s: %w", vote.VoteID, ports.ErrAlreadyExists)
		}
	}
	if err := s.checkAuditAndOutbox(ca, co); err != nil {
		return domain.WorkflowInstance{}, err
	}

	// Mutate: only the mutable fields of the instance.
	cur.CurrentState = cmd.Instance.CurrentState
	cur.Status = cmd.Instance.Status
	cur.StateSeq = cmd.Instance.StateSeq
	cur.EntityContext = newCtx
	cur.UpdatedAt = cmd.Instance.UpdatedAt.UTC()
	cur.Version = cmd.ExpectedVersion + 1
	s.instances[instanceID] = cur
	if vote != nil {
		s.votes[instanceID] = append(s.votes[instanceID], *vote)
		s.voteKeys[vk] = struct{}{}
		s.voteIDs[vote.VoteID] = struct{}{}
	}
	s.insertAuditAndOutbox(instanceID, ca, co)
	return s.getInstanceLocked(instanceID)
}

// checkAuditAndOutbox verifies unique keys of a pending audit entry and outbox
// batch (including duplicates within the batch). Caller holds s.mu.
func (s *Store) checkAuditAndOutbox(a domain.AuditEntry, msgs []domain.OutboxMessage) error {
	if _, dup := s.auditIDs[a.EventID]; dup {
		return fmt.Errorf("audit event %s: %w", a.EventID, ports.ErrAlreadyExists)
	}
	seen := make(map[string]struct{}, len(msgs))
	for _, m := range msgs {
		if _, dup := s.outbox[m.MessageID]; dup {
			return fmt.Errorf("outbox message %s: %w", m.MessageID, ports.ErrAlreadyExists)
		}
		if _, dup := seen[m.MessageID]; dup {
			return fmt.Errorf("outbox message %s: %w", m.MessageID, ports.ErrAlreadyExists)
		}
		seen[m.MessageID] = struct{}{}
	}
	return nil
}

// insertAuditAndOutbox stores already-cloned, already-validated values. Caller holds s.mu.
func (s *Store) insertAuditAndOutbox(instanceID string, a domain.AuditEntry, msgs []domain.OutboxMessage) {
	s.audit[instanceID] = append(s.audit[instanceID], a)
	s.auditIDs[a.EventID] = struct{}{}
	for _, m := range msgs {
		s.outbox[m.MessageID] = m
	}
}

// ---------------------------------------------------------------------------
// Outbox

func (s *Store) ClaimPending(ctx context.Context, batchSize int, leaseDuration time.Duration, now time.Time) ([]domain.OutboxMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	out := []domain.OutboxMessage{}
	if batchSize <= 0 {
		return out, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	var due []domain.OutboxMessage
	for _, m := range s.outbox {
		switch {
		case m.Status == domain.OutboxPending && !m.NextRetryAt.After(now):
			due = append(due, m)
		case m.Status == domain.OutboxProcessing && m.LockedUntil != nil && !m.LockedUntil.After(now):
			due = append(due, m)
		}
	}
	sort.Slice(due, func(i, j int) bool {
		a, b := due[i], due[j]
		if !a.NextRetryAt.Equal(b.NextRetryAt) {
			return a.NextRetryAt.Before(b.NextRetryAt)
		}
		return a.MessageID < b.MessageID
	})
	if len(due) > batchSize {
		due = due[:batchSize]
	}
	lockedUntil := now.Add(leaseDuration).UTC()
	for _, m := range due {
		lu := lockedUntil
		m.Status = domain.OutboxProcessing
		m.LockedUntil = &lu
		m.UpdatedAt = now.UTC()
		s.outbox[m.MessageID] = m
		out = append(out, cloneMessage(m))
	}
	return out, nil
}

func (s *Store) MarkSent(ctx context.Context, messageID string, now time.Time) error {
	return s.mark(ctx, messageID, now, func(m *domain.OutboxMessage) {
		m.Status = domain.OutboxSent
	})
}

func (s *Store) MarkRetry(ctx context.Context, messageID string, nextRetryAt time.Time, lastErr string, now time.Time) error {
	return s.mark(ctx, messageID, now, func(m *domain.OutboxMessage) {
		m.Status = domain.OutboxPending
		m.NextRetryAt = nextRetryAt.UTC()
		m.LastError = lastErr
	})
}

func (s *Store) MarkFailed(ctx context.Context, messageID string, lastErr string, now time.Time) error {
	return s.mark(ctx, messageID, now, func(m *domain.OutboxMessage) {
		m.Status = domain.OutboxFailed
		m.LastError = lastErr
	})
}

func (s *Store) mark(ctx context.Context, messageID string, now time.Time, apply func(*domain.OutboxMessage)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	m, ok := s.outbox[messageID]
	if !ok || m.Status != domain.OutboxProcessing {
		return fmt.Errorf("processing outbox message %s: %w", messageID, ports.ErrNotFound)
	}
	apply(&m)
	m.Attempts++
	m.LockedUntil = nil
	m.UpdatedAt = now.UTC()
	s.outbox[messageID] = m
	return nil
}

func (s *Store) GetOutboxMessage(ctx context.Context, messageID string) (domain.OutboxMessage, error) {
	if err := ctx.Err(); err != nil {
		return domain.OutboxMessage{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	m, ok := s.outbox[messageID]
	if !ok {
		return domain.OutboxMessage{}, fmt.Errorf("outbox message %s: %w", messageID, ports.ErrNotFound)
	}
	return cloneMessage(m), nil
}

// ---------------------------------------------------------------------------
// Deep copies. Maps go through a JSON round-trip, which both breaks aliasing
// and normalizes values (numbers become float64) the same way a real database
// would; slices and pointers are copied explicitly.

func cloneMap(m map[string]any) (map[string]any, error) {
	if m == nil {
		return nil, nil
	}
	b, err := json.Marshal(m)
	if err != nil {
		return nil, fmt.Errorf("memory store: map is not JSON-serializable: %w", err)
	}
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, fmt.Errorf("memory store: map is not JSON-serializable: %w", err)
	}
	return out, nil
}

// mustCloneMap is used on read paths: stored maps were already validated by cloneMap.
func mustCloneMap(m map[string]any) map[string]any {
	out, err := cloneMap(m)
	if err != nil {
		panic(err)
	}
	return out
}

func cloneStrings(in []string) []string {
	if in == nil {
		return nil
	}
	return append([]string{}, in...)
}

func cloneDefinition(d domain.WorkflowDefinition) (domain.WorkflowDefinition, error) {
	out := d
	out.CreatedAt = d.CreatedAt.UTC()
	if d.States != nil {
		out.States = make([]domain.StateSpec, len(d.States))
		for i, st := range d.States {
			meta, err := cloneMap(st.Meta)
			if err != nil {
				return domain.WorkflowDefinition{}, err
			}
			st.Meta = meta
			out.States[i] = st
		}
	}
	if d.Transitions != nil {
		out.Transitions = make([]domain.TransitionSpec, len(d.Transitions))
		for i, tr := range d.Transitions {
			tr.AllowedRoles = cloneStrings(tr.AllowedRoles)
			if tr.PostActions != nil {
				pas := make([]domain.PostActionSpec, len(tr.PostActions))
				for j, pa := range tr.PostActions {
					cfg, err := cloneMap(pa.Config)
					if err != nil {
						return domain.WorkflowDefinition{}, err
					}
					pa.Config = cfg
					pas[j] = pa
				}
				tr.PostActions = pas
			}
			out.Transitions[i] = tr
		}
	}
	return out, nil
}

func mustCloneDefinition(d domain.WorkflowDefinition) domain.WorkflowDefinition {
	out, err := cloneDefinition(d)
	if err != nil {
		panic(err)
	}
	return out
}

func cloneVote(v domain.ApprovalVote) domain.ApprovalVote {
	v.Roles = cloneStrings(v.Roles)
	v.VotedAt = v.VotedAt.UTC()
	return v
}

func cloneInstance(in domain.WorkflowInstance) (domain.WorkflowInstance, error) {
	out := in
	ctxMap, err := cloneMap(in.EntityContext)
	if err != nil {
		return domain.WorkflowInstance{}, err
	}
	out.EntityContext = ctxMap
	out.CreatedAt = in.CreatedAt.UTC()
	out.UpdatedAt = in.UpdatedAt.UTC()
	if in.Votes != nil {
		out.Votes = make([]domain.ApprovalVote, len(in.Votes))
		for i, v := range in.Votes {
			out.Votes[i] = cloneVote(v)
		}
	}
	return out, nil
}

func mustCloneInstance(in domain.WorkflowInstance) domain.WorkflowInstance {
	out := in
	out.EntityContext = mustCloneMap(in.EntityContext)
	out.Votes = nil
	return out
}

func cloneAudit(a domain.AuditEntry) (domain.AuditEntry, error) {
	details, err := cloneMap(a.Details)
	if err != nil {
		return domain.AuditEntry{}, err
	}
	a.Details = details
	a.OccurredAt = a.OccurredAt.UTC()
	return a, nil
}

func mustCloneAudit(a domain.AuditEntry) domain.AuditEntry {
	a.Details = mustCloneMap(a.Details)
	return a
}

func cloneMessage(m domain.OutboxMessage) domain.OutboxMessage {
	if m.Payload != nil {
		m.Payload = append([]byte{}, m.Payload...)
	}
	if m.LockedUntil != nil {
		lu := m.LockedUntil.UTC()
		m.LockedUntil = &lu
	}
	m.NextRetryAt = m.NextRetryAt.UTC()
	m.CreatedAt = m.CreatedAt.UTC()
	m.UpdatedAt = m.UpdatedAt.UTC()
	return m
}
