package mongodb

import (
	"errors"
	"fmt"
	"strings"

	"go.mongodb.org/mongo-driver/v2/mongo"

	"github.com/faizulg/workflow-engine/internal/ports"
)

const (
	codeWriteConflict = 112

	labelTransientTxn       = "TransientTransactionError"
	labelUnknownCommitState = "UnknownTransactionCommitResult"

	// Index names. voteRoundIndex is matched in duplicate-key error messages to tell
	// a duplicate vote (same instance/round/actor) apart from a duplicate vote_id.
	voteRoundIndex = "uq_votes_round_actor"
)

// isPortsError reports whether err already wraps one of the vendor-neutral sentinels.
func isPortsError(err error) bool {
	for _, s := range []error{
		ports.ErrNotFound, ports.ErrVersionConflict, ports.ErrDuplicateVote, ports.ErrAlreadyExists,
		ports.ErrInvalidState, ports.ErrForbidden, ports.ErrGuardFailed,
	} {
		if errors.Is(err, s) {
			return true
		}
	}
	return false
}

func hasErrorLabel(err error, label string) bool {
	var le mongo.LabeledError
	return errors.As(err, &le) && le.HasErrorLabel(label)
}

func hasErrorCode(err error, code int) bool {
	var se mongo.ServerError
	return errors.As(err, &se) && se.HasErrorCode(code)
}

// isTxnConflict: a write conflict (code 112) or any error labelled
// TransientTransactionError. Such transactions can be retried as a whole, so they
// are surfaced as ErrVersionConflict and the engine's bounded retry loop re-reads.
func isTxnConflict(err error) bool {
	return hasErrorCode(err, codeWriteConflict) || hasErrorLabel(err, labelTransientTxn)
}

// isDuplicateVoteKey: duplicate key error raised by the (instance_id, round_key, actor_id)
// unique index (identified by index name in the server message).
func isDuplicateVoteKey(err error) bool {
	return mongo.IsDuplicateKeyError(err) && strings.Contains(err.Error(), voteRoundIndex)
}

// mapTxnError translates an error from inside or at the end of a transaction.
// Precedence: existing ports sentinel > duplicate key > txn conflict > wrapped raw error.
func mapTxnError(op string, err error) error {
	switch {
	case err == nil:
		return nil
	case isPortsError(err):
		return err
	case mongo.IsDuplicateKeyError(err):
		return fmt.Errorf("mongodb: %s: %w: %v", op, ports.ErrAlreadyExists, err)
	case isTxnConflict(err):
		return fmt.Errorf("mongodb: %s: %w: %v", op, ports.ErrVersionConflict, err)
	default:
		return fmt.Errorf("mongodb: %s: %w", op, err)
	}
}

// mapVoteInsertError translates an error from inserting an approval vote.
func mapVoteInsertError(err error) error {
	switch {
	case err == nil:
		return nil
	case isDuplicateVoteKey(err):
		return fmt.Errorf("mongodb: insert vote: %w", ports.ErrDuplicateVote)
	case mongo.IsDuplicateKeyError(err):
		// Duplicate vote_id (_id) rather than a duplicate round vote.
		return fmt.Errorf("mongodb: insert vote: %w: %v", ports.ErrAlreadyExists, err)
	default:
		return err // mapped later by mapTxnError
	}
}

// mapWriteError translates errors from non-transactional writes (e.g. CreateDefinition).
func mapWriteError(op string, err error) error {
	switch {
	case err == nil:
		return nil
	case mongo.IsDuplicateKeyError(err):
		return fmt.Errorf("mongodb: %s: %w: %v", op, ports.ErrAlreadyExists, err)
	default:
		return fmt.Errorf("mongodb: %s: %w", op, err)
	}
}

// mapFindError maps mongo.ErrNoDocuments to ports.ErrNotFound.
func mapFindError(op string, err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, mongo.ErrNoDocuments):
		return fmt.Errorf("mongodb: %s: %w", op, ports.ErrNotFound)
	default:
		return fmt.Errorf("mongodb: %s: %w", op, err)
	}
}
