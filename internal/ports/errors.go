package ports

import "errors"

var (
	ErrNotFound        = errors.New("not found")
	ErrVersionConflict = errors.New("optimistic version conflict")
	ErrDuplicateVote   = errors.New("actor already voted in current approval round")
	ErrInvalidState    = errors.New("invalid state or transition")
	ErrForbidden       = errors.New("actor not permitted")
	ErrGuardFailed     = errors.New("guard condition not satisfied")
	// ADDITION: unique-key collisions that are not votes (definition (workflow_id,version), instance_id, message_id).
	ErrAlreadyExists = errors.New("already exists")
)
