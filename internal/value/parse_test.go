package value

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"strconv"
	"testing"
	"time"

	pb "cloud.google.com/go/firestore/apiv1/firestorepb"
	"google.golang.org/genproto/googleapis/type/latlng"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func anyString(r *rand.Rand) string {
	parts := []string{"a", "Gạch ốp lát", "\"", "\\", "\n", "\t", "\u0001", "\x00", "😀", "/", "<&>", "\u2028", " ", "{", "]", ",", ":"}
	s := ""
	for range r.IntN(6) {
		s += parts[r.IntN(len(parts))]
	}
	return s
}

func anyValue(r *rand.Rand, depth int) *pb.Value {
	n := 11
	if depth == 0 {
		n = 9
	}
	switch r.IntN(n) {
	case 0:
		return &pb.Value{ValueType: &pb.Value_NullValue{}}
	case 1:
		return &pb.Value{ValueType: &pb.Value_BooleanValue{BooleanValue: r.IntN(2) == 0}}
	case 2:
		return &pb.Value{ValueType: &pb.Value_IntegerValue{IntegerValue: int64(r.Uint64())}}
	case 3:
		return &pb.Value{ValueType: &pb.Value_DoubleValue{DoubleValue: []float64{math.Inf(1), math.Inf(-1), math.Copysign(0, -1), r.NormFloat64(), 1e300}[r.IntN(5)]}}
	case 4:
		return &pb.Value{ValueType: &pb.Value_TimestampValue{TimestampValue: timestamppb.New(time.UnixMicro(r.Int64N(4e15)))}}
	case 5, 6:
		return &pb.Value{ValueType: &pb.Value_StringValue{StringValue: anyString(r)}}
	case 7:
		return &pb.Value{ValueType: &pb.Value_BytesValue{BytesValue: []byte(anyString(r))}}
	case 8:
		return &pb.Value{ValueType: &pb.Value_GeoPointValue{GeoPointValue: &latlng.LatLng{Latitude: r.Float64() * 90, Longitude: -r.Float64()}}}
	case 9:
		a := &pb.ArrayValue{}
		for range r.IntN(4) {
			a.Values = append(a.Values, anyValue(r, depth-1))
		}
		return &pb.Value{ValueType: &pb.Value_ArrayValue{ArrayValue: a}}
	default:
		return &pb.Value{ValueType: &pb.Value_MapValue{MapValue: &pb.MapValue{Fields: anyFields(r, depth-1)}}}
	}
}

func anyFields(r *rand.Rand, depth int) map[string]*pb.Value {
	m := map[string]*pb.Value{}
	for range r.IntN(5) {
		m[strconv.Quote(anyString(r))] = anyValue(r, depth)
	}
	return m
}

func docOf(fields map[string]*pb.Value) *pb.Document { return &pb.Document{Fields: fields} }

// TestParserAgreesWithEncodingJSON decodes random documents, compact and spaced
// the way Postgres prints jsonb, with both decoders.
func TestParserAgreesWithEncodingJSON(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	for i := range 20000 {
		in := anyFields(r, 4)
		data, err := MarshalFields(in)
		if err != nil {
			t.Fatal(err)
		}
		if i%2 == 0 {
			var v any
			if err := json.Unmarshal(data, &v); err != nil {
				t.Fatal(err)
			}
			data, _ = json.MarshalIndent(v, " ", "\t")
		}
		var raw map[string]json.RawMessage
		if err := json.Unmarshal(data, &raw); err != nil {
			t.Fatal(err)
		}
		want, err := refDecodeMap(raw, nil)
		if err != nil {
			t.Fatal(err)
		}
		got, err := UnmarshalFields(data)
		if err != nil {
			t.Fatalf("%s: %v", data, err)
		}
		if !proto.Equal(docOf(got), docOf(want)) {
			t.Fatalf("%s\n got %v\nwant %v", data, got, want)
		}
	}
}

// TestParserRejectsWhatIsNotADocument: damaged data is an error, never a panic
// or a shorter document.
func TestParserRejectsWhatIsNotADocument(t *testing.T) {
	whole := `{"a": {"m": {"x": {"a": [{"i": "1"}, {"s": "h\\u00e9"}]}}}, "b": {"g": ["1", "2"]}, "c": {"b": true}, "d": {"z": null}}`
	if _, err := UnmarshalFields([]byte(whole)); err != nil {
		t.Fatal(err)
	}
	for i := range len(whole) {
		if _, err := UnmarshalFields([]byte(whole[:i])); err == nil {
			t.Errorf("accepted %q", whole[:i])
		}
	}
	for _, bad := range []string{`{} x`, `{"a": {}}`, `{"a": {"i": "1", "s": "x"}}`, `{"a": {"i": 1}}`, `{"a": {"q": "1"}}`, `{"a": {"v": 0}}`,
		`{"a": {"v": -1}}`, `{"a": {"g": ["1"]}}`, `{"a": {"g": ["1", "2", "3"]}}`, `{"a" {"i": "1"}}`, `{"a": {"i": "1"},}`, `{"a": {"a": [{"i": "1"},]}}`, `[]`, `null`, ``} {
		if f, err := UnmarshalFields([]byte(bad)); err == nil {
			t.Errorf("accepted %q as %v", bad, f)
		}
	}
}

func BenchmarkUnmarshalOrder(b *testing.B) {
	line := &pb.Value{ValueType: &pb.Value_MapValue{MapValue: &pb.MapValue{Fields: map[string]*pb.Value{
		"name":  {ValueType: &pb.Value_StringValue{StringValue: "Gạch ốp lát 60x60"}},
		"price": {ValueType: &pb.Value_IntegerValue{IntegerValue: 125000}},
		"qty":   {ValueType: &pb.Value_IntegerValue{IntegerValue: 12}},
	}}}}
	data, err := MarshalFields(map[string]*pb.Value{
		"items":  {ValueType: &pb.Value_ArrayValue{ArrayValue: &pb.ArrayValue{Values: []*pb.Value{line, line, line, line, line}}}},
		"status": {ValueType: &pb.Value_StringValue{StringValue: "pending"}},
	})
	if err != nil {
		b.Fatal(err)
	}
	for b.Loop() {
		if _, err := UnmarshalFields(data); err != nil {
			b.Fatal(err)
		}
	}
}

// refDecode is the plain encoding/json decoder the parser has to agree with. vecs holds the vectors {"v": i} refers to.
func refDecode(raw json.RawMessage, vecs [][]byte) (*pb.Value, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, fmt.Errorf("value: bad tagged value: %w", err)
	}
	if len(obj) != 1 {
		return nil, fmt.Errorf("value: tagged value must have exactly one key, got %d", len(obj))
	}
	for tag, payload := range obj {
		switch tag {
		case "z":
			return &pb.Value{ValueType: &pb.Value_NullValue{}}, nil
		case "b":
			var b bool
			if err := json.Unmarshal(payload, &b); err != nil {
				return nil, err
			}
			return &pb.Value{ValueType: &pb.Value_BooleanValue{BooleanValue: b}}, nil
		case "i":
			var s string
			if err := json.Unmarshal(payload, &s); err != nil {
				return nil, err
			}
			n, err := strconv.ParseInt(s, 10, 64)
			if err != nil {
				return nil, fmt.Errorf("value: bad int64 %q: %w", s, err)
			}
			return &pb.Value{ValueType: &pb.Value_IntegerValue{IntegerValue: n}}, nil
		case "d":
			var s string
			if err := json.Unmarshal(payload, &s); err != nil {
				return nil, err
			}
			f, err := parseDouble(s)
			if err != nil {
				return nil, err
			}
			return &pb.Value{ValueType: &pb.Value_DoubleValue{DoubleValue: f}}, nil
		case "t":
			var s string
			if err := json.Unmarshal(payload, &s); err != nil {
				return nil, err
			}
			ts, err := time.Parse(time.RFC3339Nano, s)
			if err != nil {
				return nil, fmt.Errorf("value: bad timestamp %q: %w", s, err)
			}
			return &pb.Value{ValueType: &pb.Value_TimestampValue{TimestampValue: timestamppb.New(ts)}}, nil
		case "s":
			var s string
			if err := json.Unmarshal(payload, &s); err != nil {
				return nil, err
			}
			return &pb.Value{ValueType: &pb.Value_StringValue{StringValue: s}}, nil
		case "s0":
			var s string
			if err := json.Unmarshal(payload, &s); err != nil {
				return nil, err
			}
			b, err := base64.StdEncoding.DecodeString(s)
			if err != nil {
				return nil, fmt.Errorf("value: bad s0 payload: %w", err)
			}
			return &pb.Value{ValueType: &pb.Value_StringValue{StringValue: string(b)}}, nil
		case "y":
			var s string
			if err := json.Unmarshal(payload, &s); err != nil {
				return nil, err
			}
			b, err := base64.StdEncoding.DecodeString(s)
			if err != nil {
				return nil, fmt.Errorf("value: bad bytes payload: %w", err)
			}
			return &pb.Value{ValueType: &pb.Value_BytesValue{BytesValue: b}}, nil
		case "r":
			var s string
			if err := json.Unmarshal(payload, &s); err != nil {
				return nil, err
			}
			return &pb.Value{ValueType: &pb.Value_ReferenceValue{ReferenceValue: s}}, nil
		case "g":
			var pair []string
			if err := json.Unmarshal(payload, &pair); err != nil {
				return nil, err
			}
			if len(pair) != 2 {
				return nil, fmt.Errorf("value: geopoint needs [lat,lng], got %d elements", len(pair))
			}
			lat, err := parseDouble(pair[0])
			if err != nil {
				return nil, err
			}
			lng, err := parseDouble(pair[1])
			if err != nil {
				return nil, err
			}
			return &pb.Value{ValueType: &pb.Value_GeoPointValue{
				GeoPointValue: &latlng.LatLng{Latitude: lat, Longitude: lng},
			}}, nil
		case "a":
			var elems []json.RawMessage
			if err := json.Unmarshal(payload, &elems); err != nil {
				return nil, err
			}
			values := make([]*pb.Value, 0, len(elems))
			for _, el := range elems {
				v, err := refDecode(el, vecs)
				if err != nil {
					return nil, err
				}
				values = append(values, v)
			}
			return &pb.Value{ValueType: &pb.Value_ArrayValue{ArrayValue: &pb.ArrayValue{Values: values}}}, nil
		case "m":
			var raw map[string]json.RawMessage
			if err := json.Unmarshal(payload, &raw); err != nil {
				return nil, err
			}
			fields, err := refDecodeMap(raw, vecs)
			if err != nil {
				return nil, err
			}
			return &pb.Value{ValueType: &pb.Value_MapValue{MapValue: &pb.MapValue{Fields: fields}}}, nil
		case "v":
			var i int
			if err := json.Unmarshal(payload, &i); err != nil {
				return nil, err
			}
			if i < 0 || i >= len(vecs) {
				return nil, fmt.Errorf("value: vector %d is missing, document has %d", i, len(vecs))
			}
			return unpackVector(vecs[i])
		default:
			return nil, fmt.Errorf("value: unknown tag %q", tag)
		}
	}
	panic("unreachable")
}

func refDecodeMap(raw map[string]json.RawMessage, vecs [][]byte) (map[string]*pb.Value, error) {
	fields := make(map[string]*pb.Value, len(raw))
	for k, rv := range raw {
		v, err := refDecode(rv, vecs)
		if err != nil {
			return nil, fmt.Errorf("field %q: %w", k, err)
		}
		fields[k] = v
	}
	return fields, nil
}
