package e2e

import (
	"context"
	"fmt"
	"slices"
	"testing"
)

// TestListDocuments: direct children only, parents that exist only through a
// subcollection included, across more than one page.
func TestListDocuments(t *testing.T) {
	startKord(t)
	ctx := context.Background()
	client := newClient(t)
	col := client.Collection("parents")
	var want []string
	for i := range 320 {
		id := fmt.Sprintf("p%03d", i)
		want = append(want, id)
		if _, err := col.Doc(id).Set(ctx, map[string]any{"i": i}); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{"ghost/kids/k1", "p000/kids/k1", "p000/kids/k2"} {
		if _, err := client.Doc("parents/"+path).Set(ctx, map[string]any{}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := client.Doc("parents2/other").Set(ctx, map[string]any{}); err != nil {
		t.Fatal(err)
	}
	want = slices.Concat([]string{"ghost"}, want)

	refs, err := col.DocumentRefs(ctx).GetAll()
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range refs {
		got = append(got, r.ID)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got %d ids %v..., want %d", len(got), got[:min(5, len(got))], len(want))
	}
}
