package store

import (
	"context"
	"strings"
	"testing"

	pb "cloud.google.com/go/firestore/apiv1/firestorepb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
	"time"
)

// Migrations are known by name: one that sorts before another already applied
// still runs, and one this binary does not have stops it.
func TestMigrationsAreKnownByName(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()

	// The state an older kord left: numbers only.
	if _, err := s.Pool.Exec(ctx, `
		DELETE FROM schema_migrations WHERE version > 8;
		DROP TABLE ttl_policies;
		ALTER TABLE schema_migrations DROP COLUMN name`); err != nil {
		t.Fatal(err)
	}
	if err := s.migrate(ctx); err != nil {
		t.Fatalf("upgrade from numbered migrations: %v", err)
	}
	if _, err := s.TTLPolicies(ctx); err != nil {
		t.Fatal(err)
	}

	names := append([]string{}, numbered...)
	names = append(names, "0008_other_branch.sql", "0009_ttl.sql")
	ran := 0
	read := func(name string) (string, error) {
		ran++
		if name != "0008_other_branch.sql" {
			t.Errorf("%s ran again", name)
		}
		return `CREATE TABLE other_branch (x int)`, nil
	}
	for range 2 {
		if err := s.applyMigrations(ctx, names, read); err != nil {
			t.Fatal(err)
		}
	}
	if ran != 1 {
		t.Errorf("ran %d times", ran)
	}
	if err := s.migrate(ctx); err == nil || !strings.Contains(err.Error(), "0008_other_branch.sql") {
		t.Errorf("an unknown migration was accepted: %v", err)
	}
}

func TestImportedDocumentsKeepTheirTimes(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	name := idxParent + "/bank/a"
	created := time.Date(2025, 1, 2, 3, 4, 5, 678901000, time.UTC)
	updated := created.Add(time.Hour)
	setDoc(t, s, name, map[string]*pb.Value{"v": ival(1)}) // an earlier copy
	w := &pb.Write{Operation: &pb.Write_Update{Update: &pb.Document{Name: name, Fields: map[string]*pb.Value{"v": ival(2)},
		CreateTime: timestamppb.New(created), UpdateTime: timestamppb.New(updated)}}}
	check := func(wantCreated, wantUpdated time.Time) {
		t.Helper()
		docs, err := s.GetDocuments(ctx, []string{name})
		if err != nil {
			t.Fatal(err)
		}
		if d := docs[name]; !d.CreateTime.Equal(wantCreated) || !d.UpdateTime.Equal(wantUpdated) {
			t.Errorf("times %v, %v; want %v, %v", d.CreateTime, d.UpdateTime, wantCreated, wantUpdated)
		}
	}
	if _, _, err := s.CommitImported(ctx, []*pb.Write{w}); err != nil {
		t.Fatal(err)
	}
	check(created, updated)
	// An ordinary commit ignores them and keeps the creation time.
	_, now, err := s.Commit(ctx, []*pb.Write{w})
	if err != nil {
		t.Fatal(err)
	}
	check(created, now)
	// Deleted and written again in one commit: a new document.
	_, now, err = s.Commit(ctx, []*pb.Write{{Operation: &pb.Write_Delete{Delete: name}}, w})
	if err != nil {
		t.Fatal(err)
	}
	check(now, now)
}

func TestUnlockedTransactionsAreBounded(t *testing.T) {
	var r txnRegistry
	var last []byte
	for range maxUnlockedTxns {
		id, _, err := r.begin(lockNone)
		if err != nil {
			t.Fatal(err)
		}
		last = id
	}
	if _, _, err := r.begin(lockNone); status.Code(err) != codes.ResourceExhausted {
		t.Errorf("one too many: %v", err)
	}
	if _, _, err := r.begin(lockContended); err != nil {
		t.Errorf("a trusted caller was refused: %v", err)
	}
	r.drop(last)
	if _, _, err := r.begin(lockNone); err != nil {
		t.Errorf("after one ended: %v", err)
	}
}
