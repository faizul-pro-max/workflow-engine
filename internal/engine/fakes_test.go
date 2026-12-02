package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/faizulg/workflow-engine/internal/domain"
	"github.com/faizulg/workflow-engine/internal/ports"
	"github.com/faizulg/workflow-engine/internal/rules"
)

// fakeStore is an in-memory ports.WorkflowStore honoring the frozen contract.
type fakeStore struct {
	mu        sync.Mutex
	defs      map[string]map[int]domain.WorkflowDefinition
	instances map[string]domain.WorkflowInstance
	votes     map[string][]domain.ApprovalVote
	audit     map[string][]domain.AuditEntry
	outbox    []domain.OutboxMessage

	// injected failures
	commitConflicts atomic.Int64 // next N CommitTransition calls return ErrVersionConflict
	createDefDups   atomic.Int64 // next N CreateDefinition calls return ErrAlreadyExists
	commitCalls     atomic.Int64
}

var _ ports.WorkflowStore = (*fakeStore)(nil)

func newFakeStore() *fakeStore {
	return &fakeStore{
		defs:      map[string]map[int]domain.WorkflowDefinition{},
		instances: map[string]domain.WorkflowInstance{},
		votes:     map[string][]domain.ApprovalVote{},
		audit:     map[string][]domain.AuditEntry{},
	}
}

// clone deep-copies through JSON so callers never share memory with the store.
func clone[T any](v T) T {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	var out T
	if err := json.Unmarshal(b, &out); err != nil {
		panic(err)
	}
	return out
}

func (s *fakeStore) CreateDefinition(_ context.Context, def domain.WorkflowDefinition) error {
	if s.createDefDups.Load() > 0 {
		s.createDefDups.Add(-1)
		return ports.ErrAlreadyExists
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.defs[def.WorkflowID] == nil {
		s.defs[def.WorkflowID] = map[int]domain.WorkflowDefinition{}
	}
	if _, ok := s.defs[def.WorkflowID][def.Version]; ok {
		return ports.ErrAlreadyExists
	}
	s.defs[def.WorkflowID][def.Version] = clone(def)
	return nil
}

func (s *fakeStore) GetDefinition(_ context.Context, id string, version int) (domain.WorkflowDefinition, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.defs[id][version]
	if !ok {
		return domain.WorkflowDefinition{}, ports.ErrNotFound
	}
	return clone(d), nil
}

func (s *fakeStore) GetLatestDefinition(_ context.Context, id string) (domain.WorkflowDefinition, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	best := 0
	for v := range s.defs[id] {
		best = max(best, v)
	}
	if best == 0 {
		return domain.WorkflowDefinition{}, ports.ErrNotFound
	}
	return clone(s.defs[id][best]), nil
}

func (s *fakeStore) CreateInstance(_ context.Context, inst domain.WorkflowInstance, a domain.AuditEntry, out []domain.OutboxMessage) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.instances[inst.InstanceID]; ok {
		return ports.ErrAlreadyExists
	}
	if _, ok := s.defs[inst.WorkflowID][inst.WorkflowVersion]; !ok {
		return ports.ErrNotFound
	}
	inst.Votes = nil
	s.instances[inst.InstanceID] = clone(inst)
	s.audit[inst.InstanceID] = append(s.audit[inst.InstanceID], clone(a))
	s.outbox = append(s.outbox, clone(out)...)
	return nil
}

func (s *fakeStore) getLocked(id string) (domain.WorkflowInstance, error) {
	inst, ok := s.instances[id]
	if !ok {
		return domain.WorkflowInstance{}, ports.ErrNotFound
	}
	inst = clone(inst)
	votes := clone(s.votes[id])
	sort.SliceStable(votes, func(i, j int) bool {
		if !votes[i].VotedAt.Equal(votes[j].VotedAt) {
			return votes[i].VotedAt.Before(votes[j].VotedAt)
		}
		return votes[i].VoteID < votes[j].VoteID
	})
	inst.Votes = votes
	return inst, nil
}

func (s *fakeStore) GetInstance(_ context.Context, id string) (domain.WorkflowInstance, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.getLocked(id)
}

func (s *fakeStore) ListInstancesByEntity(_ context.Context, et, eid string) ([]domain.WorkflowInstance, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []domain.WorkflowInstance{}
	for id, inst := range s.instances {
		if inst.EntityType == et && inst.EntityID == eid {
			full, _ := s.getLocked(id)
			out = append(out, full)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].InstanceID < out[j].InstanceID })
	return out, nil
}

func (s *fakeStore) GetAuditTrail(_ context.Context, id string) ([]domain.AuditEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]domain.AuditEntry{}, clone(s.audit[id])...), nil
}

func (s *fakeStore) CommitTransition(_ context.Context, cmd ports.TransitionCommit) (domain.WorkflowInstance, error) {
	s.commitCalls.Add(1)
	if s.commitConflicts.Load() > 0 {
		s.commitConflicts.Add(-1)
		return domain.WorkflowInstance{}, ports.ErrVersionConflict
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	id := cmd.Instance.InstanceID
	cur, ok := s.instances[id]
	if !ok {
		return domain.WorkflowInstance{}, ports.ErrNotFound
	}
	if cur.Version != cmd.ExpectedVersion {
		return domain.WorkflowInstance{}, ports.ErrVersionConflict
	}
	if v := cmd.AppendedVote; v != nil {
		for _, old := range s.votes[id] {
			if old.RoundKey == v.RoundKey && old.ActorID == v.ActorID {
				return domain.WorkflowInstance{}, ports.ErrDuplicateVote
			}
		}
		s.votes[id] = append(s.votes[id], clone(*v))
	}
	cur.CurrentState = cmd.Instance.CurrentState
	cur.Status = cmd.Instance.Status
	cur.StateSeq = cmd.Instance.StateSeq
	cur.EntityContext = clone(cmd.Instance.EntityContext)
	cur.UpdatedAt = cmd.Instance.UpdatedAt
	cur.Version = cmd.ExpectedVersion + 1
	s.instances[id] = cur
	s.audit[id] = append(s.audit[id], clone(cmd.Audit))
	s.outbox = append(s.outbox, clone(cmd.Outbox)...)
	return s.getLocked(id)
}

func (s *fakeStore) messages() []domain.OutboxMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	return clone(s.outbox)
}

// fakeEvaluator implements rules.Evaluator with a tiny expression language:
//
//	""            => true
//	"true"/"false"
//	"boom"        => runtime error wrapping rules.ErrEvaluation
//	"bad syntax"  => *rules.CompileError (Check and Evaluate)
//	"a.b.c == true && x.y == true"   => paths resolved against doc/invoice/ctx/actor
//	"invoice.amount <= N || doc.hs_verified == true" (customs example)
type fakeEvaluator struct{ calls atomic.Int64 }

var _ rules.Evaluator = (*fakeEvaluator)(nil)

func (f *fakeEvaluator) Check(expr string) error {
	if strings.Contains(expr, "bad syntax") {
		return &rules.CompileError{Expression: expr, Issues: []rules.Issue{{Message: "syntax error"}}}
	}
	return nil
}

func (f *fakeEvaluator) Evaluate(_ context.Context, _ rules.ProgramKey, expr string, act rules.Activation) (bool, error) {
	f.calls.Add(1)
	if err := f.Check(expr); err != nil {
		return false, err
	}
	expr = strings.TrimSpace(expr)
	switch expr {
	case "", "true":
		return true, nil
	case "false":
		return false, nil
	case "boom":
		return false, fmt.Errorf("%w: no such key", rules.ErrEvaluation)
	}
	vars := map[string]any{
		"ctx":   act.EntityContext,
		"actor": map[string]any{"id": act.ActorID},
	}
	for k, v := range act.EntityContext {
		if k == "doc" || k == "invoice" {
			vars[k] = v
		}
	}
	for _, alt := range strings.Split(expr, "||") {
		ok := true
		for _, term := range strings.Split(alt, "&&") {
			if !evalTerm(strings.TrimSpace(term), vars) {
				ok = false
				break
			}
		}
		if ok {
			return true, nil
		}
	}
	return false, nil
}

func lookup(vars map[string]any, path string) any {
	var cur any = vars
	for _, p := range strings.Split(path, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = m[p]
	}
	return cur
}

func evalTerm(term string, vars map[string]any) bool {
	if l, r, ok := strings.Cut(term, "=="); ok {
		v := lookup(vars, strings.TrimSpace(l))
		return fmt.Sprint(v) == strings.TrimSpace(r)
	}
	if l, r, ok := strings.Cut(term, "<="); ok {
		v, isNum := lookup(vars, strings.TrimSpace(l)).(float64)
		var n float64
		fmt.Sscan(strings.TrimSpace(r), &n)
		return isNum && v <= n
	}
	panic("fakeEvaluator: unsupported term " + term)
}

// stepClock advances 1ms per call so ordering by time is deterministic.
type stepClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *stepClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(time.Millisecond)
	return c.t
}

type harness struct {
	t     *testing.T
	store *fakeStore
	eval  *fakeEvaluator
	eng   *Engine
}

func newHarness(t *testing.T, mut ...func(*Options)) *harness {
	t.Helper()
	st := newFakeStore()
	ev := &fakeEvaluator{}
	clk := &stepClock{t: time.Date(2026, 1, 2, 3, 4, 5, 123456789, time.FixedZone("X", 3600))}
	opts := Options{Clock: clk.Now, RetryBaseDelay: time.Microsecond}
	for _, m := range mut {
		m(&opts)
	}
	return &harness{t: t, store: st, eval: ev, eng: New(st, ev, opts)}
}
