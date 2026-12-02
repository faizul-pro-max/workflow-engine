package engine

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMergeContext(t *testing.T) {
	tests := []struct {
		name        string
		base, patch map[string]any
		want        map[string]any
	}{
		{"nil both", nil, nil, map[string]any{}},
		{"base only", map[string]any{"a": 1.0}, nil, map[string]any{"a": 1.0}},
		{"patch wins scalar", map[string]any{"a": 1.0}, map[string]any{"a": 2.0}, map[string]any{"a": 2.0}},
		{"nested merge",
			map[string]any{"doc": map[string]any{"x": true, "y": map[string]any{"z": 1.0, "k": "v"}}},
			map[string]any{"doc": map[string]any{"y": map[string]any{"z": 2.0}, "w": "n"}},
			map[string]any{"doc": map[string]any{"x": true, "w": "n", "y": map[string]any{"z": 2.0, "k": "v"}}}},
		{"array replaces", map[string]any{"a": []any{1.0, 2.0}}, map[string]any{"a": []any{3.0}}, map[string]any{"a": []any{3.0}}},
		{"null replaces", map[string]any{"a": map[string]any{"b": 1.0}}, map[string]any{"a": nil}, map[string]any{"a": nil}},
		{"map replaces scalar", map[string]any{"a": 1.0}, map[string]any{"a": map[string]any{"b": 1.0}}, map[string]any{"a": map[string]any{"b": 1.0}}},
		{"scalar replaces map", map[string]any{"a": map[string]any{"b": 1.0}}, map[string]any{"a": "s"}, map[string]any{"a": "s"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, MergeContext(tc.base, tc.patch))
		})
	}
}

func TestMergeContextDoesNotMutate(t *testing.T) {
	base := map[string]any{"doc": map[string]any{"x": 1.0}, "arr": []any{map[string]any{"q": 1.0}}}
	patch := map[string]any{"doc": map[string]any{"y": 2.0}}
	out := MergeContext(base, patch)
	out["doc"].(map[string]any)["z"] = 3.0
	out["arr"].([]any)[0].(map[string]any)["q"] = 9.0
	require.Equal(t, map[string]any{"x": 1.0}, base["doc"])
	require.Equal(t, 1.0, base["arr"].([]any)[0].(map[string]any)["q"])
	require.Equal(t, map[string]any{"y": 2.0}, patch["doc"])
}

func TestNormalizeContext(t *testing.T) {
	type s struct {
		A int `json:"a"`
	}
	out, err := NormalizeContext(map[string]any{"n": 5, "s": s{A: 2}, "l": []int{1}})
	require.NoError(t, err)
	require.Equal(t, map[string]any{"n": 5.0, "s": map[string]any{"a": 2.0}, "l": []any{1.0}}, out)

	out, err = NormalizeContext(nil)
	require.NoError(t, err)
	require.NotNil(t, out)
	require.Empty(t, out)

	_, err = NormalizeContext(map[string]any{"bad": make(chan int)})
	require.True(t, errors.Is(err, ErrInvalidRequest))
}
