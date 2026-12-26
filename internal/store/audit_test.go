package store

import (
	"bytes"
	"context"
	"fmt"
	"math/rand"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	pb "cloud.google.com/go/firestore/apiv1/firestorepb"

	"github.com/omelas-tech/kor/internal/index"
	"github.com/omelas-tech/kor/internal/pgtest"
	"github.com/omelas-tech/kor/internal/query"
)

// noise is text Postgres cannot compress.
func noise(n int) string {
	r := rand.New(rand.NewSource(int64(n)))
	var b bytes.Buffer
	for b.Len() < n {
		b.WriteByte(byte('!' + r.Intn(90)))
	}
	return b.String()
}

func updateTime(t *testing.T, s *Store, name string) time.Time {
	t.Helper()
	docs, err := s.GetDocuments(context.Background(), []string{name})
	if err != nil || docs[name] == nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return docs[name].UpdateTime
}

// Commits queued on one document start in one order and finish in another. The
// later one must still get the later update time, or listeners drop its change.
func TestUpdateTimeNeverGoesBack(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	setDoc(t, s, docName, map[string]*pb.Value{"n": ival(0)})

	// A commit that began first but has to wait for a lock.
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `SELECT 1 FROM documents WHERE name = $1 FOR UPDATE`, docName); err != nil {
		t.Fatal(err)
	}
	done := make(chan time.Time)
	go func() {
		_, at, err := s.Commit(ctx, []*pb.Write{setWrite(docName, map[string]*pb.Value{"n": ival(2)})})
		if err != nil {
			t.Error(err)
		}
		done <- at
	}()
	time.Sleep(200 * time.Millisecond)
	first := time.Now().UTC().Truncate(time.Microsecond)
	if _, err := tx.Exec(ctx, `UPDATE documents SET update_time = $2 WHERE name = $1`, docName, first); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if at := <-done; !at.After(first) {
		t.Errorf("the second commit is stamped %v, before the first, %v", at, first)
	}

	// The same when the clock went back.
	future := time.Now().UTC().Add(time.Hour).Truncate(time.Microsecond)
	if _, err := s.Pool.Exec(ctx, `UPDATE documents SET update_time = $2 WHERE name = $1`, docName, future); err != nil {
		t.Fatal(err)
	}
	setDoc(t, s, docName, map[string]*pb.Value{"n": ival(3)})
	if at := updateTime(t, s, docName); !at.After(future) {
		t.Errorf("update time went from %v to %v", future, at)
	}
}

func postsQuery(t *testing.T, author string) *query.Query {
	return mkQuery(t, &pb.StructuredQuery{From: from("posts"), Where: eqFilter("author", sval(author))})
}

func foundNames(t *testing.T, s *Store, q *query.Query) []string {
	t.Helper()
	var out []string
	if err := s.RunQuery(context.Background(), q, func(d *Doc) error {
		out = append(out, d.Name)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

// `kor index` runs in another process, and kord learns of its changes only at
// the next reload. Nothing written, and no query, may go wrong in between.
func TestIndexChangesFromAnotherProcess(t *testing.T) {
	dsn := pgtest.DSN(t)
	ctx := context.Background()
	open := func() *Store {
		s, err := Open(ctx, dsn)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(s.Close)
		return s
	}
	kord, cli := open(), open()
	name := func(i int) string { return fmt.Sprintf("%s/posts/p%05d", idxParent, i) }
	const seeded = 1200
	for i := range seeded {
		setDoc(t, kord, name(i), map[string]*pb.Value{"author": sval("ann")})
	}

	// Writes keep coming while the index is registered and backfilled.
	var stop atomic.Bool
	var wg sync.WaitGroup
	var created atomic.Int64
	for w := range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; !stop.Load(); i++ {
				var ws []*pb.Write
				ws = append(ws, setWrite(fmt.Sprintf("%s/posts/n%d-%d", idxParent, w, i), map[string]*pb.Value{"author": sval("ann")}))
				ws = append(ws, setWrite(name(i*4+w), map[string]*pb.Value{"author": sval("bob")}))
				if i*4+w >= seeded {
					ws = ws[:1]
				}
				if _, _, err := kord.Commit(ctx, ws); err != nil {
					t.Error(err)
					return
				}
				created.Add(1)
			}
		}()
	}
	d := idxDef("posts", index.Field{Path: "author"})
	if err := cli.SetIndexes(ctx, []index.Def{d}); err != nil {
		t.Fatal(err)
	}
	if _, err := cli.BackfillIndex(ctx, d); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	stop.Store(true)
	wg.Wait()

	for _, author := range []string{"ann", "bob"} {
		want := foundNames(t, kord, postsQuery(t, author)) // no index in its registry's ready set yet
		before := cli.IndexedQueries()
		got := foundNames(t, cli, postsQuery(t, author))
		if cli.IndexedQueries() == before {
			t.Fatal("the index was not used")
		}
		if len(want) == 0 || strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("%s: the index finds %d documents, there are %d", author, len(got), len(want))
		}
	}

	// kord uses the index; the CLI drops it.
	if _, err := kord.LoadIndexes(ctx); err != nil {
		t.Fatal(err)
	}
	want := len(foundNames(t, kord, postsQuery(t, "ann")))
	if _, err := cli.DropIndex(ctx, d); err != nil {
		t.Fatal(err)
	}
	if got := len(foundNames(t, kord, postsQuery(t, "ann"))); got != want {
		t.Errorf("after the drop: %d documents, want %d", got, want)
	}
	setDoc(t, kord, name(1), map[string]*pb.Value{"author": sval("ann")})
	if n, _ := kord.CountIndexEntries(ctx, d); n != 0 {
		t.Errorf("%d entries of a dropped index", n)
	}
}

// Values too long for a Postgres index row are stored, and still found.
func TestLongIndexedValues(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	d := idxDef("posts", index.Field{Path: "author"}, index.Field{Path: "note"})
	if err := s.SetIndexes(ctx, []index.Def{d}); err != nil {
		t.Fatal(err)
	}
	put := func(id, note string) {
		t.Helper()
		setDoc(t, s, idxParent+"/posts/"+id, map[string]*pb.Value{"author": sval("ann"), "note": sval(note)})
	}
	q := mkQuery(t, &pb.StructuredQuery{From: from("posts"), Where: eqFilter("author", sval("ann")),
		OrderBy: []*pb.StructuredQuery_Order{orderBy("note", pb.StructuredQuery_ASCENDING)}})
	check := func(want int, indexed bool) {
		t.Helper()
		before := s.IndexedQueries()
		if got := foundNames(t, s, q); len(got) != want {
			t.Errorf("found %v, want %d documents", got, want)
		}
		if used := s.IndexedQueries() > before; used != indexed {
			t.Errorf("index used = %v, want %v", used, indexed)
		}
	}
	put("short", "a")
	put("fits", noise(2500))
	put("long", noise(5000))
	if _, err := s.BackfillIndex(ctx, d); err != nil {
		t.Fatal(err)
	}
	check(3, false)
	put("long", "b")
	check(3, true)
	put("long", noise(300_000))
	check(3, false)
	deleteDoc(t, s, idxParent+"/posts/long")
	check(2, true)
}

// A page of large images stops early, always makes progress, and loses nothing.
func TestFeedPageIsBoundedByImageSize(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	if _, err := s.RegisterFeedImages(ctx, []string{"big"}); err != nil {
		t.Fatal(err)
	}
	const n = 30
	text := noise(1_900_000)
	for i := range n {
		setDoc(t, s, fmt.Sprintf("%s/big/%02d", idxParent, i), map[string]*pb.Value{"t": sval(text)})
	}
	var cur Cursor
	seen, pages := 0, 0
	for {
		page, err := s.ReadFeed(ctx, cur, nil, true, 200)
		if err != nil {
			t.Fatal(err)
		}
		if len(page) == 0 {
			break
		}
		size := 0
		for _, c := range page {
			if want := fmt.Sprintf("%s/big/%02d", idxParent, seen); c.DocName != want || c.After == nil {
				t.Fatalf("event %d is %s", seen, c.DocName)
			}
			size += len(c.After.GetFields()["t"].GetStringValue())
			seen++
		}
		if size > maxFeedImages+2_000_000 {
			t.Errorf("a page holds %d bytes", size)
		}
		pages++
		last := page[len(page)-1]
		cur = Cursor{XID: last.XID, Seq: last.Seq}
	}
	if seen != n || pages < 3 {
		t.Errorf("%d events in %d pages, want %d in several", seen, pages, n)
	}
}
