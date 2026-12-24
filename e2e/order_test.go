package e2e

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"testing"

	pb "cloud.google.com/go/firestore/apiv1/firestorepb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/encoding"
	"google.golang.org/grpc/mem"
	"google.golang.org/protobuf/encoding/protowire"
)

// rawResponses keeps response bytes as they arrived: a decoded map has no order.
type rawResponses struct{ encoding.CodecV2 }

func (c rawResponses) Unmarshal(data mem.BufferSlice, v any) error {
	if p, ok := v.(*pb.BatchGetDocumentsResponse); ok {
		p.Transaction = data.Materialize()
		return nil
	}
	return c.CodecV2.Unmarshal(data, v)
}

// TestFieldOrderIsStable: every read of a document carries its fields and map
// keys in the same order, as Firestore's does.
func TestFieldOrderIsStable(t *testing.T) {
	startKord(t)
	ctx := context.Background()
	m := map[string]any{}
	for _, k := range []string{"zeta", "alpha", "B", "a", "é", "aa", "_x", "Z", "mu", "nu"} {
		m[k] = 1
	}
	ref := newClient(t).Collection("order").Doc("d")
	if _, err := ref.Set(ctx, map[string]any{"top": m, "arr": []any{m}, "x": 1, "y": 2, "z": 3}); err != nil {
		t.Fatal(err)
	}

	conn, err := grpc.NewClient(os.Getenv("FIRESTORE_EMULATOR_HOST"), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	client := pb.NewFirestoreClient(conn)
	var first []byte
	for read := range 20 {
		stream, err := client.BatchGetDocuments(ctx, &pb.BatchGetDocumentsRequest{
			Database:  "projects/kor-e2e/databases/(default)",
			Documents: []string{ref.Path},
		}, grpc.ForceCodecV2(rawResponses{encoding.GetCodecV2("proto")}))
		if err != nil {
			t.Fatal(err)
		}
		var doc []byte
		for {
			resp, err := stream.Recv()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			// BatchGetDocumentsResponse.found is field 1.
			for b := resp.Transaction; len(b) > 0; {
				num, typ, n := protowire.ConsumeTag(b)
				b = b[n:]
				size := protowire.ConsumeFieldValue(num, typ, b)
				if num == 1 {
					doc, _ = protowire.ConsumeBytes(b)
				}
				b = b[size:]
			}
		}
		if len(doc) == 0 {
			t.Fatal("no document in the response")
		}
		if read == 0 {
			first = doc
		} else if !bytes.Equal(first, doc) {
			t.Fatalf("read %d encodes the document differently from the first read", read+1)
		}
	}
}
