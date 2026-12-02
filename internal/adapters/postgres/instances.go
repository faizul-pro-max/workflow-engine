package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/faizulg/workflow-engine/internal/domain"
	"github.com/faizulg/workflow-engine/internal/ports"
)

const instanceCols = `instance_id, tenant_id, entity_type, entity_id, workflow_id, workflow_version,
	current_state, status, version, state_seq, created_by, entity_context, created_at, updated_at`

const voteCols = `vote_id, instance_id, transition_id, from_state, round_key, actor_id, roles,
	decision, comment, voted_at`

// CreateInstance atomically inserts the instance, its audit entry and outbox messages.
// ErrAlreadyExists on duplicate instance_id (or audit/outbox id); ErrNotFound if the
// referenced definition does not exist. inst.Votes is ignored (new instances have none).
func (s *Store) CreateInstance(ctx context.Context, inst domain.WorkflowInstance, audit domain.AuditEntry, outbox []domain.OutboxMessage) error {
	ctxJSON, err := marshalContext(inst.EntityContext)
	if err != nil {
		return fmt.Errorf("postgres: create instance: %w", err)
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("postgres: create instance: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	_, err = tx.Exec(ctx, `
		INSERT INTO workflow_instances (`+instanceCols+`)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12::jsonb, $13, $14)`,
		inst.InstanceID, inst.TenantID, inst.EntityType, inst.EntityID, inst.WorkflowID, inst.WorkflowVersion,
		inst.CurrentState, string(inst.Status), inst.Version, inst.StateSeq, inst.CreatedBy, ctxJSON,
		inst.CreatedAt, inst.UpdatedAt)
	if err != nil {
		return mapWriteErr("create instance", err, ports.ErrNotFound)
	}
	if err := insertAudit(ctx, tx, audit); err != nil {
		return err
	}
	if err := insertOutbox(ctx, tx, outbox); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("postgres: create instance: commit: %w", err)
	}
	return nil
}

// GetInstance returns the instance with ALL votes ordered by (voted_at, vote_id).
func (s *Store) GetInstance(ctx context.Context, instanceID string) (domain.WorkflowInstance, error) {
	var out domain.WorkflowInstance
	err := s.readTx(ctx, func(tx pgx.Tx) error {
		var err error
		out, err = loadInstance(ctx, tx, instanceID)
		return err
	})
	return out, err
}

// ListInstancesByEntity returns instances (with votes) ordered by (created_at, instance_id).
func (s *Store) ListInstancesByEntity(ctx context.Context, entityType, entityID string) ([]domain.WorkflowInstance, error) {
	out := []domain.WorkflowInstance{}
	err := s.readTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+instanceCols+` FROM workflow_instances
			WHERE entity_type = $1 AND entity_id = $2 ORDER BY created_at, instance_id COLLATE "C"`, entityType, entityID)
		if err != nil {
			return fmt.Errorf("postgres: list instances: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			inst, err := scanInstance(rows)
			if err != nil {
				return fmt.Errorf("postgres: list instances: %w", err)
			}
			out = append(out, inst)
		}
		if err := rows.Err(); err != nil {
			return fmt.Errorf("postgres: list instances: %w", err)
		}
		rows.Close()
		if len(out) == 0 {
			return nil
		}
		ids := make([]string, len(out))
		for i := range out {
			ids[i] = out[i].InstanceID
		}
		votes, err := loadVotes(ctx, tx, ids)
		if err != nil {
			return err
		}
		for i := range out {
			out[i].Votes = votes[out[i].InstanceID]
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// GetAuditTrail returns entries ordered by (occurred_at, event_id); empty slice when none.
func (s *Store) GetAuditTrail(ctx context.Context, instanceID string) ([]domain.AuditEntry, error) {
	rows, err := s.pool.Query(ctx, `SELECT payload_json, occurred_at FROM audit_logs
		WHERE instance_id = $1 ORDER BY occurred_at, event_id COLLATE "C"`, instanceID)
	if err != nil {
		return nil, fmt.Errorf("postgres: audit trail: %w", err)
	}
	defer rows.Close()
	out := []domain.AuditEntry{}
	for rows.Next() {
		var (
			raw []byte
			at  time.Time
		)
		if err := rows.Scan(&raw, &at); err != nil {
			return nil, fmt.Errorf("postgres: audit trail: scan: %w", err)
		}
		var e domain.AuditEntry
		if err := json.Unmarshal(raw, &e); err != nil {
			return nil, fmt.Errorf("postgres: audit trail: unmarshal: %w", err)
		}
		e.OccurredAt = at.UTC()
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("postgres: audit trail: %w", err)
	}
	return out, nil
}

// CommitTransition applies an optimistic-concurrency update plus vote/audit/outbox
// inserts in one transaction and returns the persisted instance (with all votes).
func (s *Store) CommitTransition(ctx context.Context, cmd ports.TransitionCommit) (domain.WorkflowInstance, error) {
	inst := cmd.Instance
	ctxJSON, err := marshalContext(inst.EntityContext)
	if err != nil {
		return domain.WorkflowInstance{}, fmt.Errorf("postgres: commit transition: %w", err)
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return domain.WorkflowInstance{}, fmt.Errorf("postgres: commit transition: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	row := tx.QueryRow(ctx, `
		UPDATE workflow_instances
		SET current_state = $1, status = $2, state_seq = $3, entity_context = $4::jsonb,
		    updated_at = $5, version = version + 1
		WHERE instance_id = $6 AND version = $7
		RETURNING `+instanceCols,
		inst.CurrentState, string(inst.Status), inst.StateSeq, ctxJSON, inst.UpdatedAt,
		inst.InstanceID, cmd.ExpectedVersion)
	updated, err := scanInstance(row)
	if err != nil {
		if !isNoRows(err) {
			return domain.WorkflowInstance{}, fmt.Errorf("postgres: commit transition: update: %w", err)
		}
		// 0 rows: distinguish a missing instance from a stale version.
		var one int
		qerr := tx.QueryRow(ctx, `SELECT 1 FROM workflow_instances WHERE instance_id = $1`, inst.InstanceID).Scan(&one)
		if isNoRows(qerr) {
			return domain.WorkflowInstance{}, fmt.Errorf("postgres: commit transition: %w", ports.ErrNotFound)
		}
		if qerr != nil {
			return domain.WorkflowInstance{}, fmt.Errorf("postgres: commit transition: existence check: %w", qerr)
		}
		return domain.WorkflowInstance{}, fmt.Errorf("postgres: commit transition: %w", ports.ErrVersionConflict)
	}

	if v := cmd.AppendedVote; v != nil {
		if err := insertVote(ctx, tx, *v); err != nil {
			return domain.WorkflowInstance{}, err
		}
	}
	if err := insertAudit(ctx, tx, cmd.Audit); err != nil {
		return domain.WorkflowInstance{}, err
	}
	if err := insertOutbox(ctx, tx, cmd.Outbox); err != nil {
		return domain.WorkflowInstance{}, err
	}

	votes, err := loadVotes(ctx, tx, []string{updated.InstanceID})
	if err != nil {
		return domain.WorkflowInstance{}, err
	}
	updated.Votes = votes[updated.InstanceID]

	if err := tx.Commit(ctx); err != nil {
		return domain.WorkflowInstance{}, fmt.Errorf("postgres: commit transition: commit: %w", err)
	}
	return updated, nil
}

// readTx runs fn in a read-only REPEATABLE READ transaction so multi-query reads
// (instance + votes) observe a single snapshot.
func (s *Store) readTx(ctx context.Context, fn func(pgx.Tx) error) error {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return fmt.Errorf("postgres: begin read tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := fn(tx); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("postgres: commit read tx: %w", err)
	}
	return nil
}

func loadInstance(ctx context.Context, q querier, instanceID string) (domain.WorkflowInstance, error) {
	inst, err := scanInstance(q.QueryRow(ctx, `SELECT `+instanceCols+` FROM workflow_instances WHERE instance_id = $1`, instanceID))
	if err != nil {
		return domain.WorkflowInstance{}, mapReadErr("get instance", err)
	}
	votes, err := loadVotes(ctx, q, []string{instanceID})
	if err != nil {
		return domain.WorkflowInstance{}, err
	}
	inst.Votes = votes[instanceID]
	return inst, nil
}

// scanInstance scans one row selected with instanceCols. Returned errors are unwrapped
// (pgx.ErrNoRows stays detectable).
func scanInstance(row interface{ Scan(...any) error }) (domain.WorkflowInstance, error) {
	var (
		inst       domain.WorkflowInstance
		status     string
		ctxRaw     []byte
		created    time.Time
		updatedAt  time.Time
		wfVersion  int32
		stateSeq   int64
		version    int64
		currentSt  string
		createdBy  string
		tenantID   string
		entityType string
		entityID   string
	)
	if err := row.Scan(&inst.InstanceID, &tenantID, &entityType, &entityID, &inst.WorkflowID, &wfVersion,
		&currentSt, &status, &version, &stateSeq, &createdBy, &ctxRaw, &created, &updatedAt); err != nil {
		return domain.WorkflowInstance{}, err
	}
	inst.TenantID = tenantID
	inst.EntityType = entityType
	inst.EntityID = entityID
	inst.WorkflowVersion = int(wfVersion)
	inst.CurrentState = currentSt
	inst.Status = domain.InstanceStatus(status)
	inst.Version = version
	inst.StateSeq = stateSeq
	inst.CreatedBy = createdBy
	inst.CreatedAt = created.UTC()
	inst.UpdatedAt = updatedAt.UTC()
	ec, err := unmarshalContext(ctxRaw)
	if err != nil {
		return domain.WorkflowInstance{}, err
	}
	inst.EntityContext = ec
	return inst, nil
}

// loadVotes returns votes for the given instances keyed by instance_id, each ordered by
// (voted_at, vote_id). Instances without votes are absent (nil slice).
func loadVotes(ctx context.Context, q querier, instanceIDs []string) (map[string][]domain.ApprovalVote, error) {
	rows, err := q.Query(ctx, `SELECT `+voteCols+` FROM approval_votes
		WHERE instance_id = ANY($1) ORDER BY instance_id, voted_at, vote_id COLLATE "C"`, instanceIDs)
	if err != nil {
		return nil, fmt.Errorf("postgres: load votes: %w", err)
	}
	defer rows.Close()
	out := map[string][]domain.ApprovalVote{}
	for rows.Next() {
		var (
			v        domain.ApprovalVote
			rolesRaw []byte
			decision string
			votedAt  time.Time
		)
		if err := rows.Scan(&v.VoteID, &v.InstanceID, &v.TransitionID, &v.FromState, &v.RoundKey, &v.ActorID,
			&rolesRaw, &decision, &v.Comment, &votedAt); err != nil {
			return nil, fmt.Errorf("postgres: load votes: scan: %w", err)
		}
		if err := json.Unmarshal(rolesRaw, &v.Roles); err != nil {
			return nil, fmt.Errorf("postgres: load votes: roles: %w", err)
		}
		if len(v.Roles) == 0 {
			v.Roles = nil
		}
		v.Decision = domain.VoteDecision(decision)
		v.VotedAt = votedAt.UTC()
		out[v.InstanceID] = append(out[v.InstanceID], v)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("postgres: load votes: %w", err)
	}
	return out, nil
}

func insertVote(ctx context.Context, q querier, v domain.ApprovalVote) error {
	roles := v.Roles
	if roles == nil {
		roles = []string{}
	}
	rolesJSON, err := json.Marshal(roles)
	if err != nil {
		return fmt.Errorf("postgres: insert vote: roles: %w", err)
	}
	_, err = q.Exec(ctx, `
		INSERT INTO approval_votes (`+voteCols+`)
		VALUES ($1, $2, $3, $4, $5, $6, $7::jsonb, $8, $9, $10)`,
		v.VoteID, v.InstanceID, v.TransitionID, v.FromState, v.RoundKey, v.ActorID,
		string(rolesJSON), string(v.Decision), v.Comment, v.VotedAt)
	return mapWriteErr("insert vote", err, ports.ErrNotFound)
}

func insertAudit(ctx context.Context, q querier, a domain.AuditEntry) error {
	raw, err := json.Marshal(a)
	if err != nil {
		return fmt.Errorf("postgres: insert audit: marshal: %w", err)
	}
	_, err = q.Exec(ctx, `
		INSERT INTO audit_logs (event_id, instance_id, payload_json, occurred_at)
		VALUES ($1, $2, $3::jsonb, $4)`,
		a.EventID, a.InstanceID, string(raw), a.OccurredAt)
	return mapWriteErr("insert audit", err, nil)
}

func marshalContext(m map[string]any) (string, error) {
	if m == nil {
		return "{}", nil
	}
	b, err := json.Marshal(m)
	if err != nil {
		return "", fmt.Errorf("marshal entity_context: %w", err)
	}
	return string(b), nil
}

// unmarshalContext decodes entity_context; SQL NULL / JSON null become an empty map.
func unmarshalContext(raw []byte) (map[string]any, error) {
	m := map[string]any{}
	if len(raw) == 0 {
		return m, nil
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("unmarshal entity_context: %w", err)
	}
	if m == nil {
		m = map[string]any{}
	}
	return m, nil
}
