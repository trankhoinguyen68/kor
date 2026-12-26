package store

import (
	"context"
	"slices"
	"testing"
	"time"

	pb "cloud.google.com/go/firestore/apiv1/firestorepb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func at(t time.Time) *pb.Value {
	return &pb.Value{ValueType: &pb.Value_TimestampValue{TimestampValue: timestamppb.New(t)}}
}

func TestTTLDeletesOnlyWhatExpired(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	now := time.Now()
	past, future := at(now.Add(-time.Hour)), at(now.Add(time.Hour))
	nested := &pb.Value{ValueType: &pb.Value_MapValue{MapValue: &pb.MapValue{Fields: map[string]*pb.Value{"exp": past}}}}

	setDoc(t, s, idxParent+"/limits/old", map[string]*pb.Value{"expiresAt": past})
	setDoc(t, s, idxParent+"/limits/new", map[string]*pb.Value{"expiresAt": future})
	setDoc(t, s, idxParent+"/limits/none", map[string]*pb.Value{"v": ival(1)})
	setDoc(t, s, idxParent+"/limits/text", map[string]*pb.Value{"expiresAt": str("2001-01-01T00:00:00Z")})
	setDoc(t, s, idxParent+"/limits/number", map[string]*pb.Value{"expiresAt": ival(1)})
	setDoc(t, s, idxParent+"/limits/old/limits/deep", map[string]*pb.Value{"expiresAt": past}) // collection group
	setDoc(t, s, idxParent+"/limits/old/kept/child", map[string]*pb.Value{"expiresAt": past})
	setDoc(t, s, idxParent+"/other/old", map[string]*pb.Value{"expiresAt": past})
	setDoc(t, s, idxParent+"/nested/old", map[string]*pb.Value{"meta": nested})

	if n, err := s.DeleteExpired(ctx, now); err != nil || n != 0 {
		t.Fatalf("without a policy: %d, %v", n, err)
	}
	for _, p := range []TTLPolicy{{"limits", "wrong"}, {"limits", "expiresAt"}, {"nested", "meta.exp"}} {
		if err := s.SetTTL(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SetTTL(ctx, TTLPolicy{"limits", "a..b"}); err == nil {
		t.Error("a bad field path was accepted")
	}
	if n, err := s.DeleteExpired(ctx, now); err != nil || n != 3 {
		t.Fatalf("deleted %d, %v; want 3", n, err)
	}
	var left []string
	rows, err := s.Pool.Query(ctx, `SELECT collection_id || '/' || doc_id FROM documents ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var n string
		_ = rows.Scan(&n)
		left = append(left, n)
	}
	slices.Sort(left)
	want := []string{"kept/child", "limits/new", "limits/none", "limits/number", "limits/text", "other/old"}
	if !slices.Equal(left, want) {
		t.Fatalf("left %v, want %v", left, want)
	}
	changes, err := s.Changes(ctx, Cursor{}, "", 100)
	if err != nil {
		t.Fatal(err)
	}
	deletes := 0
	for _, c := range changes {
		if c.Kind == "delete" {
			deletes++
		}
	}
	if deletes != 3 {
		t.Errorf("%d deletes in the change feed, want 3", deletes)
	}
	if ok, err := s.DropTTL(ctx, "limits"); !ok || err != nil {
		t.Errorf("drop: %v, %v", ok, err)
	}
}

// More than one batch, all expired.
func TestTTLDeletesInBatches(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	var ws []*pb.Write
	for i := range ttlBatch + 20 {
		ws = append(ws, setWrite(idxParent+"/limits/"+time.Unix(int64(i), 0).UTC().Format("150405"), map[string]*pb.Value{"e": at(time.Unix(1, 0))}))
	}
	if _, _, err := s.Commit(ctx, ws); err != nil {
		t.Fatal(err)
	}
	if err := s.SetTTL(ctx, TTLPolicy{"limits", "e"}); err != nil {
		t.Fatal(err)
	}
	if n, err := s.DeleteExpired(ctx, time.Now()); err != nil || n != len(ws) {
		t.Fatalf("deleted %d, %v; want %d", n, err, len(ws))
	}
}
