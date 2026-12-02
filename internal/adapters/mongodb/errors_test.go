package mongodb

import (
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/v2/mongo"

	"github.com/faizulg/workflow-engine/internal/ports"
)

func dupKeyErr(index string) error {
	return mongo.WriteException{WriteErrors: mongo.WriteErrors{{
		Code:    11000,
		Message: "E11000 duplicate key error collection: db.approval_votes index: " + index + " dup key: { ... }",
	}}}
}

func TestMapTxnError(t *testing.T) {
	writeConflict := mongo.CommandError{Code: 112, Name: "WriteConflict", Labels: []string{labelTransientTxn}}
	transientOnly := mongo.CommandError{Code: 251, Labels: []string{labelTransientTxn}}
	wcInWrite := mongo.WriteException{WriteErrors: mongo.WriteErrors{{Code: 112, Message: "WriteConflict"}}}

	cases := []struct {
		name string
		err  error
		want error
	}{
		{"write conflict", writeConflict, ports.ErrVersionConflict},
		{"wrapped write conflict", fmt.Errorf("x: %w", writeConflict), ports.ErrVersionConflict},
		{"transient label", transientOnly, ports.ErrVersionConflict},
		{"write conflict in write errors", wcInWrite, ports.ErrVersionConflict},
		{"duplicate key", dupKeyErr("_id_"), ports.ErrAlreadyExists},
		{"ports passthrough", fmt.Errorf("a: %w", ports.ErrDuplicateVote), ports.ErrDuplicateVote},
		{"not found passthrough", ports.ErrNotFound, ports.ErrNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.ErrorIs(t, mapTxnError("op", tc.err), tc.want)
		})
	}
	require.NoError(t, mapTxnError("op", nil))

	other := errors.New("boom")
	got := mapTxnError("op", other)
	require.ErrorIs(t, got, other)
	require.False(t, isPortsError(got))
}

func TestMapVoteInsertError(t *testing.T) {
	require.ErrorIs(t, mapVoteInsertError(dupKeyErr(voteRoundIndex)), ports.ErrDuplicateVote)
	require.ErrorIs(t, mapVoteInsertError(dupKeyErr("_id_")), ports.ErrAlreadyExists)
	wc := mongo.CommandError{Code: 112, Labels: []string{labelTransientTxn}}
	// Not a duplicate: passed through untouched, then mapped by mapTxnError.
	require.ErrorIs(t, mapTxnError("op", mapVoteInsertError(wc)), ports.ErrVersionConflict)
	require.NoError(t, mapVoteInsertError(nil))
}

func TestMapWriteAndFindErrors(t *testing.T) {
	require.ErrorIs(t, mapWriteError("op", dupKeyErr("uq_definitions_workflow_version")), ports.ErrAlreadyExists)
	require.ErrorIs(t, mapFindError("op", mongo.ErrNoDocuments), ports.ErrNotFound)
	require.ErrorIs(t, mapFindError("op", fmt.Errorf("w: %w", mongo.ErrNoDocuments)), ports.ErrNotFound)
	boom := errors.New("boom")
	require.ErrorIs(t, mapFindError("op", boom), boom)
	require.False(t, errors.Is(mapFindError("op", boom), ports.ErrNotFound))
	require.NoError(t, mapWriteError("op", nil))
	require.NoError(t, mapFindError("op", nil))
}

func TestCommitUnknownResultLabel(t *testing.T) {
	err := mongo.CommandError{Code: 50, Labels: []string{labelUnknownCommitState}}
	require.True(t, hasErrorLabel(err, labelUnknownCommitState))
	require.False(t, hasErrorLabel(errors.New("x"), labelUnknownCommitState))
}
