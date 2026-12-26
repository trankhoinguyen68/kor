package e2e

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
)

// Documents over Firestore's 1 MiB, and commits over gRPC's default 4 MiB.
func TestLargeDocuments(t *testing.T) {
	ctx := context.Background()
	startKord(t)
	client := newClient(t)
	text := strings.Repeat("đơn hàng ", 170_000) // 2,040,000 bytes
	snaps := client.Collection("big").Snapshots(ctx)
	defer snaps.Stop()
	if _, err := snaps.Next(); err != nil {
		t.Fatal(err)
	}
	b := client.Batch()
	for i := range 4 {
		b.Set(client.Doc(fmt.Sprintf("big/%d", i)), map[string]any{"t": text})
	}
	if _, err := b.Commit(ctx); err != nil {
		t.Fatalf("an 8 MB commit: %v", err)
	}
	snap, err := snaps.Next()
	if err != nil {
		t.Fatal(err)
	}
	docs, err := client.Collection("big").Where("t", "==", text).Documents(ctx).GetAll()
	if err != nil || len(docs) != 4 || snap.Size != 4 {
		t.Fatalf("query found %d, listener %d: %v", len(docs), snap.Size, err)
	}
	for _, d := range docs {
		if d.Data()["t"] != text {
			t.Errorf("%s came back different", d.Ref.ID)
		}
	}
}

// What Postgres cannot store is the caller's mistake, not an unknown error.
func TestUnstorableNames(t *testing.T) {
	startKord(t)
	client := newClient(t)
	id := func(seed string) string {
		var b strings.Builder
		for i := 0; b.Len() < 1400; i++ {
			fmt.Fprintf(&b, "%s%x", seed, i*7919%65521)
		}
		return b.String()[:1400]
	}
	_, err := client.Doc("a/"+id("x")+"/b/"+id("y")+"/c/"+id("z")).Set(context.Background(), map[string]any{"a": 1})
	wantCode(t, "a name too long to index", err, codes.InvalidArgument)
}
