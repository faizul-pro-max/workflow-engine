package storetest

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestFixturesAreMillisecondUTC(t *testing.T) {
	def := NewDefinition("wf", 1)
	inst := NewInstance(def)
	msg := NewMessage(inst.InstanceID, BaseTime.Add(1500*time.Microsecond))
	for _, ts := range []time.Time{BaseTime, At(time.Minute), def.CreatedAt, inst.CreatedAt, inst.UpdatedAt,
		NewAudit(inst).OccurredAt, msg.NextRetryAt, msg.CreatedAt} {
		require.Equal(t, time.UTC, ts.Location())
		require.Equal(t, ts, ts.Truncate(time.Millisecond))
	}
	require.NotEqual(t, NewInstance(def).InstanceID, inst.InstanceID)
}

func TestNormalizeTreatsNilAndEmptyAlike(t *testing.T) {
	type s struct {
		M map[string]any `json:"m"`
		L []string       `json:"l"`
		N int            `json:"n"`
	}
	require.Equal(t, normalize(t, s{}), normalize(t, s{M: map[string]any{}, L: []string{}}))
	require.NotEqual(t, normalize(t, s{N: 1}), normalize(t, s{N: 2}))
	require.NotEqual(t, normalize(t, s{L: []string{"a", "b"}}), normalize(t, s{L: []string{"b", "a"}}))
	// Non-UTC times must not compare equal to their UTC encoding.
	ts := BaseTime
	require.NotEqual(t, normalize(t, ts), normalize(t, ts.In(time.FixedZone("X", 3600))))
}
