package store

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"math/rand"
	"slices"
	"testing"
	"time"

	pb "cloud.google.com/go/firestore/apiv1/firestorepb"
	"google.golang.org/protobuf/types/known/wrapperspb"

	"github.com/omelas-tech/kor/internal/index"
	"github.com/omelas-tech/kor/internal/query"
)

// fillOrders stores n documents of `orders` with repeated values of n.
func fillOrders(t *testing.T, s *Store, n int) {
	t.Helper()
	var ws []*pb.Write
	for i := range n {
		ws = append(ws, &pb.Write{Operation: &pb.Write_Update{Update: &pb.Document{
			Name: fmt.Sprintf("%s/orders/d%05d", idxParent, i),
			Fields: map[string]*pb.Value{
				"at":     {ValueType: &pb.Value_IntegerValue{IntegerValue: int64(i * 7919 % 997)}},
				"branch": {ValueType: &pb.Value_StringValue{StringValue: fmt.Sprintf("b%d", i%3)}},
			},
		}}})
		if len(ws) == 500 || i == n-1 {
			if _, _, err := s.Commit(context.Background(), ws); err != nil {
				t.Fatal(err)
			}
			ws = nil
		}
	}
}

func ordersBy(t *testing.T, path string, limit, offset int32) *query.Query {
	t.Helper()
	q, err := query.Parse(idxParent, &pb.StructuredQuery{
		From:    []*pb.StructuredQuery_CollectionSelector{{CollectionId: "orders"}},
		OrderBy: []*pb.StructuredQuery_Order{{Field: &pb.StructuredQuery_FieldReference{FieldPath: path}, Direction: pb.StructuredQuery_DESCENDING}},
		Limit:   wrapperspb.Int32(limit), Offset: offset,
	})
	if err != nil {
		t.Fatal(err)
	}
	return q
}

// TestAutoIndex: a query that keeps reading a whole large collection gets the
// index it needs, and the same answer from it.
func TestAutoIndex(t *testing.T) {
	s := openStore(t)
	fillOrders(t, s, autoIndexScan)
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); s.AutoIndex(ctx, slog.New(slog.NewTextHandler(io.Discard, nil))) }()
	defer func() { stop(); <-done }()
	for on := false; !on; time.Sleep(time.Millisecond) {
		s.auto.mu.Lock()
		on = s.auto.on
		s.auto.mu.Unlock()
	}

	q := ordersBy(t, "at", 50, 0)
	want := runNames(t, s, q)
	for range autoIndexAfter - 2 {
		runNames(t, s, q)
	}
	time.Sleep(50 * time.Millisecond)
	if defs := s.indexes.forCollection("orders"); len(defs) != 0 {
		t.Fatalf("indexed too early: %v", defs)
	}
	runNames(t, s, q)
	deadline := time.Now().Add(20 * time.Second)
	for s.IndexedQueries() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("no index was built")
		}
		if got := runNames(t, s, q); !slices.Equal(got, want) {
			t.Fatalf("got %v\nwant %v", got, want)
		}
	}
	if got := runNames(t, s, q); !slices.Equal(got, want) {
		t.Fatalf("from the index: %v\nwant %v", got, want)
	}
	// A query that returns what it reads needs none.
	for range 2 * autoIndexAfter {
		runNames(t, s, ordersBy(t, "branch", 4000, 0))
	}
	time.Sleep(50 * time.Millisecond)
	if defs := s.indexes.forCollection("orders"); len(defs) != 1 {
		t.Fatalf("indexes: %v", defs)
	}
}

// TestGeneralQueryKeepsTheRightPage: cutting the candidates short while reading
// gives the page that sorting all of them gives.
func TestGeneralQueryKeepsTheRightPage(t *testing.T) {
	s := openStore(t)
	fillOrders(t, s, 3000)
	for _, path := range []string{"at", "branch"} {
		all := runNames(t, s, ordersBy(t, path, 3000, 0))
		if len(all) != 3000 {
			t.Fatal(len(all))
		}
		for range 15 {
			off, lim := rand.Intn(1500), rand.Intn(200)
			if got := runNames(t, s, ordersBy(t, path, int32(lim), int32(off))); !slices.Equal(got, all[off:off+lim]) {
				t.Fatalf("%s offset %d limit %d differ", path, off, lim)
			}
		}
	}
}

// TestBackfillSeveral: indexes filled in one pass hold what each filled alone
// would.
func TestBackfillSeveral(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	fillOrders(t, s, 1200)
	defs := []index.Def{
		{CollectionID: "orders", Fields: []index.Field{{Path: "at", Desc: true}}},
		{CollectionID: "orders", Fields: []index.Field{{Path: "branch"}, {Path: "at"}}},
		{CollectionID: "orders", Fields: []index.Field{{Path: "missing"}}},
	}
	entries := func() (out string) {
		if err := s.Pool.QueryRow(ctx, `SELECT count(*) || md5(string_agg(index_id || encode(key,'hex') || doc_name, ',' ORDER BY index_id, key)) FROM index_entries`).Scan(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	n, err := s.BackfillIndexes(ctx, defs)
	if err != nil || !slices.Equal(n, []int64{1200, 1200, 0}) {
		t.Fatal(n, err)
	}
	together := entries()
	if _, err := s.Pool.Exec(ctx, `DELETE FROM index_entries`); err != nil {
		t.Fatal(err)
	}
	for _, d := range defs {
		if _, err := s.BackfillIndex(ctx, d); err != nil {
			t.Fatal(err)
		}
	}
	if alone := entries(); alone != together {
		t.Fatalf("together %s, alone %s", together, alone)
	}
	if ready, err := s.ReadyIndexes(ctx); err != nil || len(ready) != 3 {
		t.Fatal(ready, err)
	}
	if _, err := s.BackfillIndexes(ctx, []index.Def{defs[0], {CollectionID: "other", Fields: defs[0].Fields}}); err == nil {
		t.Fatal("accepted two collections")
	}
}
