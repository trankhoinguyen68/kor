package e2e

import (
	"context"
	"testing"

	pb "cloud.google.com/go/firestore/apiv1/firestorepb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/omelas-tech/kor/internal/writes"
)

// The commit a client SDK sends after a transaction that read one document and
// wrote another, on the endpoint where rules apply.
func TestTransactionVerifyWrite(t *testing.T) {
	ctx := context.Background()
	env := startSecure(t)
	if _, err := env.admin.Doc("chats/ab").Set(ctx, map[string]any{"participants": []any{"alice", "bob"}}); err != nil {
		t.Fatal(err)
	}
	snap, err := env.admin.Doc("chats/ab").Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := grpc.NewClient(env.addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	raw := pb.NewFirestoreClient(conn)
	db := "projects/" + secureProject + "/databases/(default)"
	commit := func(uid string, seen *timestamppb.Timestamp) error {
		verify := &pb.Write{CurrentDocument: &pb.Precondition{ConditionType: &pb.Precondition_UpdateTime{UpdateTime: seen}}}
		writes.SetVerify(verify, db+"/documents/chats/ab")
		_, err := raw.Commit(metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+env.token(t, uid, nil)),
			&pb.CommitRequest{Database: db, Writes: []*pb.Write{verify}})
		return err
	}
	// Reading is enough: nothing is written, so no write rule is involved.
	if err := commit("alice", timestamppb.New(snap.UpdateTime)); err != nil {
		t.Fatalf("participant verify: %v", err)
	}
	wantCode(t, "stranger verify", commit("mallory", timestamppb.New(snap.UpdateTime)), codes.PermissionDenied)
	wantCode(t, "stale verify", commit("alice", timestamppb.New(snap.UpdateTime.Add(-1000000))), codes.FailedPrecondition)
	after, err := env.admin.Doc("chats/ab").Get(ctx)
	if err != nil || !after.UpdateTime.Equal(snap.UpdateTime) {
		t.Fatalf("verify changed the document: %v", err)
	}
}
