package e2e

import (
	"context"
	"errors"
	"slices"
	"testing"

	"cloud.google.com/go/firestore"
	"google.golang.org/api/iterator"
)

func collectionIDs(t *testing.T, it *firestore.CollectionIterator) []string {
	t.Helper()
	var ids []string
	for {
		c, err := it.Next()
		if errors.Is(err, iterator.Done) {
			return ids
		}
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, c.ID)
	}
}

// Backups and recursive deletes start from listCollections(), so it has to show
// every collection with a document anywhere below it, and no emptied one.
func TestListCollections(t *testing.T) {
	startKord(t)
	client := newClient(t)
	ctx := context.Background()
	for _, p := range []string{
		"a/1", "a/2", "a/1/sub/1",
		"ghost/missing/sub/1",                 // no document in ghost itself
		"ghost/missing/deep/x/er/1",           // two missing levels
		"a-b/1", "a0/1", "aa/1", "đơn hàng/1", // around "a/" in name order
		"emptied/1",
	} {
		if _, err := client.Doc(p).Set(ctx, map[string]any{"x": 1}); err != nil {
			t.Fatalf("Set %s: %v", p, err)
		}
	}
	if _, err := client.Doc("emptied/1").Delete(ctx); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name string
		it   *firestore.CollectionIterator
		want []string
	}{
		{"root", client.Collections(ctx), []string{"a", "a-b", "a0", "aa", "ghost", "đơn hàng"}},
		{"document", client.Doc("a/1").Collections(ctx), []string{"sub"}},
		{"missing document", client.Doc("ghost/missing").Collections(ctx), []string{"deep", "sub"}},
		{"document without collections", client.Doc("a/2").Collections(ctx), nil},
	} {
		if got := collectionIDs(t, tc.it); !slices.Equal(got, tc.want) {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}
