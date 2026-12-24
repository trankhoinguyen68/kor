package e2e

import (
	"context"
	"net"
	"testing"

	"cloud.google.com/go/firestore"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"

	"github.com/omelas-tech/kor/internal/auth"
	"github.com/omelas-tech/kor/internal/pgtest"
	"github.com/omelas-tech/kor/internal/rpc"
	"github.com/omelas-tech/kor/internal/rules"
	"github.com/omelas-tech/kor/internal/store"
)

const absentRules = `rules_version = '2';
service cloud.firestore {
  match /databases/{database}/documents {
    match /{shop}/{id} {
      allow list: if request.query.limit <= 100 && !resource.data.keys().hasAny(['cost']);
    }
  }
}`

// With SetListAbsentFields a catalogue with no forbidden document can be
// listed, and one forbidden document still denies the query that reaches it.
func TestListAbsentFields(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, pgtest.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)
	rs, err := rules.Parse(absentRules)
	if err != nil {
		t.Fatal(err)
	}
	trusted := rpc.New(st)
	client := rpc.NewClient(trusted, rs, auth.New(secureProject, auth.StaticKeys{}), secureProject, nil)
	serve := func(s *rpc.Server) string {
		lis, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		g := grpc.NewServer()
		s.Register(g)
		go func() { _ = g.Serve(lis) }()
		t.Cleanup(g.Stop)
		return lis.Addr().String()
	}
	admin := dialAs(t, serve(trusted), "")
	for path, doc := range map[string]map[string]any{
		"clean/a": {"name": "a"}, "clean/b": {"name": "b"},
		"mixed/a": {"name": "a"}, "mixed/z": {"name": "z", "cost": 5},
	} {
		if _, err := admin.Doc(path).Set(ctx, doc); err != nil {
			t.Fatal(err)
		}
	}
	anon := dialAs(t, serve(client), "")
	list := func(q firestore.Query) (int, error) {
		docs, err := q.Documents(ctx).GetAll()
		return len(docs), err
	}
	clean := anon.Collection("clean").Limit(100)

	_, err = list(clean)
	wantCode(t, "strict list", err, codes.PermissionDenied)

	client.SetListAbsentFields(true)
	if n, err := list(clean); err != nil || n != 2 {
		t.Fatalf("relaxed list: %d docs, %v", n, err)
	}
	_, err = list(anon.Collection("mixed").Limit(100))
	wantCode(t, "list reaching a forbidden doc", err, codes.PermissionDenied)
	if n, err := list(anon.Collection("mixed").Limit(1)); err != nil || n != 1 {
		t.Fatalf("page before the forbidden doc: %d docs, %v", n, err)
	}
	_, err = clean.NewAggregationQuery().WithCount("n").Get(ctx)
	wantCode(t, "count stays strict", err, codes.PermissionDenied)
}
