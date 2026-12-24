package writes

import (
	"testing"
	"time"

	pb "cloud.google.com/go/firestore/apiv1/firestorepb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// The bytes a client SDK sends: verify (5) and current_document (4).
func TestVerifyWrite(t *testing.T) {
	sent := &pb.Write{CurrentDocument: &pb.Precondition{ConditionType: &pb.Precondition_Exists{Exists: true}}}
	SetVerify(sent, "projects/p/databases/d/documents/a/b")
	wire, err := proto.Marshal(sent)
	if err != nil {
		t.Fatal(err)
	}
	w := &pb.Write{}
	if err := proto.Unmarshal(wire, w); err != nil {
		t.Fatal(err)
	}
	name, err := TargetName(w)
	if err != nil || name != "projects/p/databases/d/documents/a/b" {
		t.Fatalf("target %q, %v", name, err)
	}
	state := &DocState{Name: name, Exists: true, UpdateTime: time.Unix(1, 0)}
	if _, err := Apply(state, w, time.Unix(2, 0)); err != nil || state.Dirty || !state.UpdateTime.Equal(time.Unix(1, 0)) {
		t.Fatalf("verify changed the document: %+v, %v", state, err)
	}
	_, err = Apply(&DocState{Name: name}, w, time.Unix(2, 0))
	if status.Code(err) != codes.NotFound {
		t.Fatalf("precondition not checked: %v", err)
	}
	if _, err := TargetName(&pb.Write{}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("empty write: %v", err)
	}
}
