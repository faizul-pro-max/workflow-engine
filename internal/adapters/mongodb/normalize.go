package mongodb

import (
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// normalizeMap converts a decoded BSON document (free-form map) into the value
// shape that encoding/json would produce for the same data. A nil map stays nil
// and an empty map stays an empty (non-nil) map, so nil/empty survive a round trip.
func normalizeMap(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = normalize(v)
	}
	return out
}

// normalize recursively converts BSON-decoded values into JSON-equivalent Go values:
//
//   - bson.D / bson.M / map[string]any       -> map[string]any
//   - bson.A / []any                         -> []any
//   - int, int32, int64 (and other ints)     -> float64 (JSON numbers decode as float64)
//   - float32                                -> float64
//   - bson.DateTime / time.Time              -> time.Time in UTC
//   - bson.ObjectID                          -> hex string
//   - bson.Decimal128                        -> its string form
//   - bson.Binary                            -> []byte
//   - bson.Null / bson.Undefined             -> nil
//   - bson.Symbol / bson.JavaScript          -> string
//
// string, bool, float64 and nil are returned unchanged. Unknown types are
// returned as-is.
func normalize(v any) any {
	switch t := v.(type) {
	case nil:
		return nil
	case map[string]any:
		return normalizeMap(t)
	case bson.M:
		return normalizeMap(map[string]any(t))
	case bson.D:
		out := make(map[string]any, len(t))
		for _, e := range t {
			out[e.Key] = normalize(e.Value)
		}
		return out
	case bson.A:
		return normalizeSlice([]any(t))
	case []any:
		return normalizeSlice(t)
	case float64, string, bool:
		return t
	case float32:
		return float64(t)
	case int:
		return float64(t)
	case int8:
		return float64(t)
	case int16:
		return float64(t)
	case int32:
		return float64(t)
	case int64:
		return float64(t)
	case uint:
		return float64(t)
	case uint8:
		return float64(t)
	case uint16:
		return float64(t)
	case uint32:
		return float64(t)
	case uint64:
		return float64(t)
	case bson.DateTime:
		return t.Time().UTC()
	case time.Time:
		return t.UTC()
	case bson.ObjectID:
		return t.Hex()
	case bson.Decimal128:
		return t.String()
	case bson.Binary:
		return t.Data
	case bson.Null, bson.Undefined:
		return nil
	case bson.Symbol:
		return string(t)
	case bson.JavaScript:
		return string(t)
	default:
		return v
	}
}

func normalizeSlice(s []any) []any {
	if s == nil {
		return nil
	}
	out := make([]any, len(s))
	for i, v := range s {
		out[i] = normalize(v)
	}
	return out
}
