package e2e

import (
	"context"
	"strings"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	pb "cloud.google.com/go/firestore/apiv1/firestorepb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/omelas-tech/kor/internal/rules"
)

// Rules are decided before exists preconditions, and on the terms the write was
// sent on. The expected codes are those of the Firestore emulator (v1.23.0).
func TestRulesBeforePreconditions(t *testing.T) {
	ctx := context.Background()
	env := startSecure(t)
	rs, err := rules.Parse(`rules_version = '2';
service cloud.firestore { match /databases/{d}/documents {
  match /none/{i} { allow read, write: if false; }
  match /conly/{i} { allow create: if true; }
  match /uonly/{i} { allow update: if true; }
  match /both/{i} { allow create, update: if true; }
  match /bump/{i} { allow update: if request.resource.data.a == resource.data.a + 1; }
  match /delo/{i} { allow delete: if resource.data.a == 1; }
  match /dela/{i} { allow delete: if true; }
} }`)
	if err != nil {
		t.Fatal(err)
	}
	env.srv.SetRules(rs)
	conn, err := grpc.NewClient(env.addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	raw := pb.NewFirestoreClient(conn)
	db := "projects/" + secureProject + "/databases/(default)"
	authed := metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+env.token(t, "alice", nil))
	commit := func(ws ...*pb.Write) error {
		_, err := raw.Commit(authed, &pb.CommitRequest{Database: db, Writes: ws})
		return err
	}
	exists := func(b bool) *pb.Precondition {
		return &pb.Precondition{ConditionType: &pb.Precondition_Exists{Exists: b}}
	}
	set := func(path string, pre *pb.Precondition) *pb.Write {
		return &pb.Write{CurrentDocument: pre, Operation: &pb.Write_Update{Update: &pb.Document{
			Name:   db + "/documents/" + path,
			Fields: map[string]*pb.Value{"a": {ValueType: &pb.Value_IntegerValue{IntegerValue: 5}}},
		}}}
	}
	del := func(path string, pre *pb.Precondition) *pb.Write {
		return &pb.Write{CurrentDocument: pre, Operation: &pb.Write_Delete{Delete: db + "/documents/" + path}}
	}
	for _, col := range []string{"none", "conly", "uonly", "both", "bump"} {
		if _, err := env.admin.Doc(col+"/here").Set(ctx, map[string]any{"a": 1}); err != nil {
			t.Fatal(err)
		}
	}
	const denied = codes.PermissionDenied
	for _, c := range []struct {
		col               string
		updateGone, again codes.Code
	}{
		{"none", denied, denied},
		{"conly", denied, codes.AlreadyExists},
		{"uonly", codes.NotFound, denied},
		{"both", codes.NotFound, codes.AlreadyExists},
		{"bump", denied, denied},
	} {
		wantCode(t, c.col+": update a missing document", commit(set(c.col+"/gone", exists(true))), c.updateGone)
		wantCode(t, c.col+": create an existing document", commit(set(c.col+"/here", exists(false))), c.again)
	}
	wantCode(t, "none: delete missing", commit(del("none/gone", exists(true))), denied)
	wantCode(t, "delo: delete missing", commit(del("delo/gone", exists(true))), denied)
	wantCode(t, "dela: delete missing", commit(del("dela/gone", exists(true))), codes.NotFound)
	wantCode(t, "one denied write decides", commit(set("both/gone", exists(true)), set("none/x", nil)), denied)
	// A lost race stays a failed precondition, so the SDKs run the transaction again.
	wantCode(t, "stale version", commit(set("both/here", &pb.Precondition{
		ConditionType: &pb.Precondition_UpdateTime{UpdateTime: timestamppb.New(time.Unix(1, 0))}})), codes.FailedPrecondition)

	// Nothing of the refused commits was stored.
	for _, path := range []string{"both/gone", "none/x"} {
		if snap, _ := env.admin.Doc(path).Get(ctx); snap.Exists() {
			t.Errorf("%s was written", path)
		}
	}
	for _, col := range []string{"none", "conly", "both"} {
		snap, err := env.admin.Doc(col + "/here").Get(ctx)
		if err != nil || snap.Data()["a"] != int64(1) {
			t.Errorf("%s/here = %v, %v", col, snap.Data(), err)
		}
	}
}

// A document may pass Firestore's 1 MiB; one over 2 MiB fails the whole commit.
func TestOversizedDocumentRollsBack(t *testing.T) {
	ctx := context.Background()
	startKord(t)
	client := newClient(t)
	if _, err := client.Doc("big/full").Set(ctx, map[string]any{"p": strings.Repeat("x", 2_096_900)}); err != nil {
		t.Fatal(err)
	}
	_, err := client.Batch().
		Set(client.Doc("big/other"), map[string]any{"paid": true}).
		Set(client.Doc("big/full"), map[string]any{"more": strings.Repeat("y", 200)}, firestore.MergeAll).
		Commit(ctx)
	wantCode(t, "merge past the limit", err, codes.InvalidArgument)
	if snap, _ := client.Doc("big/other").Get(ctx); snap.Exists() {
		t.Error("the rest of the commit was stored")
	}
	if snap, err := client.Doc("big/full").Get(ctx); err != nil || snap.Data()["more"] != nil {
		t.Errorf("the oversized document changed: %v", err)
	}
}
