package e2e

import (
	"context"
	"io"
	"os"
	"slices"
	"testing"

	pb "cloud.google.com/go/firestore/apiv1/firestorepb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

// The query the Admin SDKs send for recursiveDelete: all descendants of a
// document, with no collection id.
func TestKindlessDescendantQuery(t *testing.T) {
	startKord(t)
	client := newClient(t)
	ctx := context.Background()
	for _, p := range []string{"users/u1", "users/u1/posts/p1", "users/u1/posts/p1/likes/l1", "users/u2/posts/p2"} {
		if _, err := client.Doc(p).Set(ctx, map[string]any{"x": 1}); err != nil {
			t.Fatalf("Set %s: %v", p, err)
		}
	}

	conn, err := grpc.NewClient(os.Getenv("FIRESTORE_EMULATOR_HOST"), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	root := "projects/kor-e2e/databases/(default)/documents/"
	stream, err := pb.NewFirestoreClient(conn).RunQuery(ctx, &pb.RunQueryRequest{
		Parent: root + "users/u1",
		QueryType: &pb.RunQueryRequest_StructuredQuery{StructuredQuery: &pb.StructuredQuery{
			From: []*pb.StructuredQuery_CollectionSelector{{AllDescendants: true}},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for {
		resp, err := stream.Recv()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if d := resp.GetDocument(); d != nil {
			got = append(got, d.GetName())
		}
	}
	slices.Sort(got)
	want := []string{root + "users/u1/posts/p1", root + "users/u1/posts/p1/likes/l1"}
	if !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}
