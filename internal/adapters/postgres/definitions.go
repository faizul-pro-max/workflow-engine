package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/faizulg/workflow-engine/internal/domain"
)

// CreateDefinition stores the full definition JSON. ErrAlreadyExists on duplicate (workflow_id, version).
func (s *Store) CreateDefinition(ctx context.Context, def domain.WorkflowDefinition) error {
	raw, err := json.Marshal(def)
	if err != nil {
		return fmt.Errorf("postgres: create definition: marshal: %w", err)
	}
	_, err = s.pool.Exec(ctx, `
		INSERT INTO workflow_definitions (workflow_id, version, tenant_id, definition_json, created_at)
		VALUES ($1, $2, $3, $4::jsonb, $5)`,
		def.WorkflowID, def.Version, def.TenantID, string(raw), def.CreatedAt)
	return mapWriteErr("create definition", err, nil)
}

// GetDefinition returns ErrNotFound if missing.
func (s *Store) GetDefinition(ctx context.Context, workflowID string, version int) (domain.WorkflowDefinition, error) {
	row := s.pool.QueryRow(ctx, `
		SELECT definition_json, created_at FROM workflow_definitions
		WHERE workflow_id = $1 AND version = $2`, workflowID, version)
	return scanDefinition("get definition", row)
}

// GetLatestDefinition returns the highest version; ErrNotFound if none.
func (s *Store) GetLatestDefinition(ctx context.Context, workflowID string) (domain.WorkflowDefinition, error) {
	row := s.pool.QueryRow(ctx, `
		SELECT definition_json, created_at FROM workflow_definitions
		WHERE workflow_id = $1 ORDER BY version DESC LIMIT 1`, workflowID)
	return scanDefinition("get latest definition", row)
}

func scanDefinition(op string, row interface{ Scan(...any) error }) (domain.WorkflowDefinition, error) {
	var (
		raw       []byte
		createdAt time.Time
	)
	if err := row.Scan(&raw, &createdAt); err != nil {
		return domain.WorkflowDefinition{}, mapReadErr(op, err)
	}
	var def domain.WorkflowDefinition
	if err := json.Unmarshal(raw, &def); err != nil {
		return domain.WorkflowDefinition{}, fmt.Errorf("postgres: %s: unmarshal: %w", op, err)
	}
	def.CreatedAt = createdAt.UTC()
	return def, nil
}
