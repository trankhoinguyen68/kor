package web

import (
	"testing"

	pb "cloud.google.com/go/firestore/apiv1/firestorepb"

	"github.com/omelas-tech/kor/internal/writes"
)

// The JSON commit the browser SDK sends after a transaction.
func TestRestoreVerify(t *testing.T) {
	body := []byte(`{"writes":[{"delete":"a/b"},{"verify":"c/d","currentDocument":{"exists":true}}]}`)
	req := &pb.CommitRequest{}
	if err := unmarshal.Unmarshal(body, req); err != nil {
		t.Fatal(err)
	}
	restoreVerify(body, req)
	if name, ok := writes.VerifyName(req.Writes[1]); !ok || name != "c/d" || !req.Writes[1].GetCurrentDocument().GetExists() {
		t.Fatalf("verify write: %q %v %v", name, ok, req.Writes[1])
	}
	if req.Writes[0].GetDelete() != "a/b" {
		t.Fatalf("other writes: %v", req.Writes[0])
	}
}
