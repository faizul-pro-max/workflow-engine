package engine

import (
	"encoding/json"
	"fmt"
)

// MergeContext deep-merges patch over base and returns a new map. Nested maps merge
// recursively; every other value (arrays, scalars, null) in patch replaces the base value.
// Neither input is mutated.
func MergeContext(base, patch map[string]any) map[string]any {
	out := make(map[string]any, len(base)+len(patch))
	for k, v := range base {
		out[k] = deepCopy(v)
	}
	for k, pv := range patch {
		pm, pIsMap := pv.(map[string]any)
		bm, bIsMap := out[k].(map[string]any)
		if pIsMap && bIsMap {
			out[k] = MergeContext(bm, pm)
			continue
		}
		out[k] = deepCopy(pv)
	}
	return out
}

func deepCopy(v any) any {
	switch t := v.(type) {
	case map[string]any:
		m := make(map[string]any, len(t))
		for k, x := range t {
			m[k] = deepCopy(x)
		}
		return m
	case []any:
		s := make([]any, len(t))
		for i, x := range t {
			s[i] = deepCopy(x)
		}
		return s
	default:
		return v
	}
}

// NormalizeContext JSON round-trips m so it contains only JSON-native Go types
// (map[string]any, []any, float64, string, bool, nil). A nil input yields an empty map.
func NormalizeContext(m map[string]any) (map[string]any, error) {
	if len(m) == 0 {
		return map[string]any{}, nil
	}
	b, err := json.Marshal(m)
	if err != nil {
		return nil, fmt.Errorf("%w: entity_context is not JSON-serializable: %v", ErrInvalidRequest, err)
	}
	out := map[string]any{}
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, fmt.Errorf("%w: entity_context: %v", ErrInvalidRequest, err)
	}
	return out, nil
}
