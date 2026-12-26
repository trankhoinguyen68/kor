package value

// EstimateSize approximates a document's encoded payload in bytes. It only has
// to be good enough to keep a batch under a message-size cap, so it uses fixed
// costs for scalars rather than encoding anything.
func EstimateSize(v any) int {
	switch t := v.(type) {
	case nil:
		return 1
	case string:
		return len(t) + 2
	case []byte:
		return len(t) + 2
	case map[string]any:
		n := 2
		for k, val := range t {
			n += len(k) + 3 + EstimateSize(val)
		}
		return n
	case []any:
		n := 2
		for _, val := range t {
			n += EstimateSize(val) + 1
		}
		return n
	default:
		// numbers, bools, timestamps, refs, geopoints
		return 16
	}
}
