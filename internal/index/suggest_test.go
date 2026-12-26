package index

import (
	"testing"

	pb "cloud.google.com/go/firestore/apiv1/firestorepb"
)

func TestSuggest(t *testing.T) {
	asc, desc := pb.StructuredQuery_ASCENDING, pb.StructuredQuery_DESCENDING
	in := func(path string, op pb.StructuredQuery_FieldFilter_Operator) *pb.StructuredQuery_Filter {
		return cmpf(path, op, &pb.Value{ValueType: &pb.Value_ArrayValue{ArrayValue: &pb.ArrayValue{Values: []*pb.Value{intv(1), intv(2)}}}})
	}
	for _, c := range []struct {
		where *pb.StructuredQuery_Filter
		order []*pb.StructuredQuery_Order
		want  string // "" = none
	}{
		{nil, []*pb.StructuredQuery_Order{ord("at", desc)}, "orders|at desc"},
		{gtf("at", intv(5)), nil, "orders|at asc"},
		{eqf("branch", strv("HQ")), []*pb.StructuredQuery_Order{ord("at", desc)}, "orders|branch asc|at desc"},
		// The order filters come in makes no difference.
		{andf(eqf("b", intv(1)), eqf("a", intv(1))), []*pb.StructuredQuery_Order{ord("c", asc), ord("d", desc)}, "orders|a asc|b asc|c asc|d desc"},
		{andf(eqf("b", intv(1)), in("s", pb.StructuredQuery_FieldFilter_IN)), []*pb.StructuredQuery_Order{ord("at", desc)}, "orders|b asc|s asc|at desc"},
		{cmpf("tags", pb.StructuredQuery_FieldFilter_ARRAY_CONTAINS, strv("x")), []*pb.StructuredQuery_Order{ord("at", desc)}, "orders|tags contains|at desc"},
		{in("tags", pb.StructuredQuery_FieldFilter_ARRAY_CONTAINS_ANY), []*pb.StructuredQuery_Order{ord("at", desc)}, "orders|tags contains|at desc"},
		// Nothing an index helps with, or nothing the planner would use.
		{nil, nil, ""},
		{cmpf("s", pb.StructuredQuery_FieldFilter_NOT_EQUAL, intv(1)), nil, ""},
	} {
		q := parse(t, &pb.StructuredQuery{From: from("orders"), Where: c.where, OrderBy: c.order})
		d, ok := Suggest(q)
		if ok != (c.want != "") || (ok && d.Spec() != c.want) {
			t.Errorf("%v %v: %q %v, want %q", c.where, c.order, d.Spec(), ok, c.want)
		}
		if ok {
			if back, err := ParseSpec(d.Spec()); err != nil || back.ID() != d.ID() {
				t.Errorf("%s does not survive being stored: %v", d.Spec(), err)
			}
		}
	}
}
