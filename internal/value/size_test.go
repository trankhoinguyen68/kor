package value

import (
	"strings"
	"testing"

	pb "cloud.google.com/go/firestore/apiv1/firestorepb"
	"google.golang.org/genproto/googleapis/type/latlng"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func str(n int) *pb.Value {
	return &pb.Value{ValueType: &pb.Value_StringValue{StringValue: strings.Repeat("x", n)}}
}

// The boundaries were measured on the Firestore emulator (v1.23.0), whose limit
// is 1 MiB: with a 900,000 byte string in "o", the longest string "p" it takes.
// Kor counts the same way, so what it allows on top goes into "o".
func TestDocumentSizeBoundary(t *testing.T) {
	const db = "projects/p/databases/(default)/documents/"
	arr := func(vs ...*pb.Value) *pb.Value {
		return &pb.Value{ValueType: &pb.Value_ArrayValue{ArrayValue: &pb.ArrayValue{Values: vs}}}
	}
	obj := func(m map[string]*pb.Value) *pb.Value {
		return &pb.Value{ValueType: &pb.Value_MapValue{MapValue: &pb.MapValue{Fields: m}}}
	}
	dbl := &pb.Value{ValueType: &pb.Value_DoubleValue{DoubleValue: 1}}
	one := &pb.Value{ValueType: &pb.Value_IntegerValue{IntegerValue: 1}}
	for _, c := range []struct {
		what, name string
		extra      *pb.Value
		max        int
	}{
		{"plain", "a/b", nil, 148518},
		{"long name", "collection/document12", nil, 148500},
		{"subcollection", "a/b/c/dd", nil, 148513},
		{"integer", "a/b", one, 148508},
		{"double", "a/b", dbl, 148508},
		{"boolean", "a/b", &pb.Value{ValueType: &pb.Value_BooleanValue{BooleanValue: true}}, 148515},
		{"null", "a/b", &pb.Value{ValueType: &pb.Value_NullValue{}}, 148515},
		{"timestamp", "a/b", &pb.Value{ValueType: &pb.Value_TimestampValue{TimestampValue: timestamppb.Now()}}, 148508},
		{"geopoint", "a/b", &pb.Value{ValueType: &pb.Value_GeoPointValue{GeoPointValue: &latlng.LatLng{}}}, 148500},
		{"bytes", "a/b", &pb.Value{ValueType: &pb.Value_BytesValue{BytesValue: []byte("abc")}}, 148513},
		{"utf-8", "a/b", &pb.Value{ValueType: &pb.Value_StringValue{StringValue: "hé"}}, 148512},
		{"empty map", "a/b", obj(nil), 148515},
		{"map", "a/b", obj(map[string]*pb.Value{"kk": str(1)}), 148511},
		{"empty array", "a/b", arr(), 148515},
		{"array", "a/b", arr(str(2), one), 148505},
		{"reference", "a/b", &pb.Value{ValueType: &pb.Value_ReferenceValue{ReferenceValue: db + "q/rr"}}, 148495},
		{"vector", "a/b", obj(map[string]*pb.Value{
			"__type__": {ValueType: &pb.Value_StringValue{StringValue: "__vector__"}},
			"value":    arr(dbl, dbl, dbl)}), 148492},
	} {
		fields := map[string]*pb.Value{"o": str(900_000 + MaxDocumentSize - 1<<20), "p": str(c.max)}
		if c.extra != nil {
			fields["i"] = c.extra
		}
		if err := CheckLimits(db+c.name, fields); err != nil {
			t.Errorf("%s: at the limit: %v", c.what, err)
		}
		fields["p"] = str(c.max + 1)
		if err := CheckLimits(db+c.name, fields); err == nil {
			t.Errorf("%s: one byte over the limit was accepted", c.what)
		}
	}
}

func TestPropertyLimits(t *testing.T) {
	const doc = "projects/p/databases/(default)/documents/a/"
	one := &pb.Value{ValueType: &pb.Value_IntegerValue{IntegerValue: 1}}
	nested := func(v *pb.Value) *pb.Value {
		return &pb.Value{ValueType: &pb.Value_MapValue{MapValue: &pb.MapValue{Fields: map[string]*pb.Value{"n": v}}}}
	}
	for _, c := range []struct {
		what, id string
		fields   map[string]*pb.Value
		ok       bool
	}{
		{"longest string", "z", map[string]*pb.Value{"p": str(2_097_063)}, true},
		{"longer string", "z", map[string]*pb.Value{"p": str(2_097_064)}, false},
		{"longer nested string", "z", map[string]*pb.Value{"m": nested(str(2_097_064))}, false},
		{"longest field name", "z", map[string]*pb.Value{strings.Repeat("f", 1500): one}, true},
		{"longer field name", "z", map[string]*pb.Value{strings.Repeat("f", 1501): one}, false},
		{"longest id", strings.Repeat("d", 1500), nil, true},
		{"longer id", strings.Repeat("d", 1501), nil, false},
	} {
		if err := CheckLimits(doc+c.id, c.fields); (err == nil) != c.ok {
			t.Errorf("%s: err = %v, want ok = %v", c.what, err, c.ok)
		}
	}
}
