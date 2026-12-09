package migrate

import (
	"encoding/json"
	"fmt"
	"sort"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// normalize converts any BSON-ish value into plain Go values with every number as float64, so
// that specs we declare and specs the server returns can be compared regardless of int32/int64.
// Document key order is preserved only where it matters (index keys use orderedKeys instead).
func normalize(v any) any {
	switch t := v.(type) {
	case nil:
		return nil
	case bson.D:
		m := map[string]any{}
		for _, e := range t {
			m[e.Key] = normalize(e.Value)
		}
		return m
	case bson.M:
		m := map[string]any{}
		for k, e := range t {
			m[k] = normalize(e)
		}
		return m
	case map[string]any:
		m := map[string]any{}
		for k, e := range t {
			m[k] = normalize(e)
		}
		return m
	case bson.A:
		out := make([]any, len(t))
		for i, e := range t {
			out[i] = normalize(e)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, e := range t {
			out[i] = normalize(e)
		}
		return out
	case []string:
		out := make([]any, len(t))
		for i, e := range t {
			out[i] = e
		}
		return out
	case bson.Raw:
		var d bson.D
		if err := bson.Unmarshal(t, &d); err != nil {
			return fmt.Sprintf("<raw:%v>", err)
		}
		return normalize(d)
	case int:
		return float64(t)
	case int32:
		return float64(t)
	case int64:
		return float64(t)
	case float32:
		return float64(t)
	default:
		return t
	}
}

// canon returns a canonical JSON string of a normalized value (maps sorted by encoding/json).
func canon(v any) string {
	b, err := json.Marshal(normalize(v))
	if err != nil {
		return fmt.Sprintf("<unmarshalable:%v>", err)
	}
	return string(b)
}

// rawToD decodes a bson.Raw document into an ordered bson.D.
func rawToD(r bson.Raw) bson.D {
	var d bson.D
	_ = bson.Unmarshal(r, &d)
	return d
}

// orderedKeys renders index keys preserving order, e.g. `email:1,createdAt:-1`.
func orderedKeys(d bson.D) string {
	s := ""
	for i, e := range d {
		if i > 0 {
			s += ","
		}
		s += fmt.Sprintf("%s:%v", e.Key, normalize(e.Value))
	}
	return s
}

func sortedStrings(in []string) []string {
	out := append([]string(nil), in...)
	sort.Strings(out)
	return out
}
