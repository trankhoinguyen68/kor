package store

import (
	"context"
	"fmt"
	"testing"

	pb "cloud.google.com/go/firestore/apiv1/firestorepb"

	"github.com/omelas-tech/kor/internal/pgtest"
)

func logChange(t *testing.T, s *Store, xid int64, doc string) {
	t.Helper()
	if _, err := s.Pool.Exec(context.Background(), `
		INSERT INTO changelog (xid, doc_name, collection_id, kind) VALUES ($1::text::xid8, $2, 'posts', 'write')`,
		fmt.Sprint(xid), idxParent+"/posts/"+doc); err != nil {
		t.Fatal(err)
	}
}

// drain reads the feed to its end in small pages, as a consumer does.
func drain(t *testing.T, s *Store, cur Cursor) (names []string, end Cursor) {
	t.Helper()
	for range 100 {
		page, err := s.ReadFeed(context.Background(), cur, []string{"posts"}, false, 3)
		if err != nil {
			t.Fatal(err)
		}
		if len(page) == 0 {
			return names, cur
		}
		for _, c := range page {
			names = append(names, c.DocName[len(idxParent+"/posts/"):])
			cur = Cursor{XID: c.XID, Seq: c.Seq}
		}
	}
	t.Fatal("the feed never ends")
	return nil, cur
}

// Transaction ids are numbers: 99 comes before 100. Ordering them as text lost
// events whenever a page crossed a power of ten, and pinned the head there.
func TestChangelogOrdersTransactionIDsAsNumbers(t *testing.T) {
	s := openStore(t)
	want := ""
	for x := int64(95); x <= 105; x++ {
		logChange(t, s, x, fmt.Sprint(x))
		want += fmt.Sprint(x, " ")
	}
	names, end := drain(t, s, Cursor{XID: 90})
	got := ""
	for _, n := range names {
		got += n + " "
	}
	if got != want {
		t.Errorf("feed delivered %s; want %s", got, want)
	}
	head, err := s.FeedHead(context.Background())
	if err != nil || head != end || head.XID != 105 {
		t.Errorf("head = %+v (%v), want the last event %+v", head, err, end)
	}
}

// A dump restored into another cluster: its events carry transaction ids the
// new cluster has not reached. They must stay in the past, and new writes must
// reach a consumer whatever cursor it kept.
func TestFeedSurvivesRestoreIntoAnotherCluster(t *testing.T) {
	const old = int64(50_000_000) // far beyond the test cluster's counter
	for _, tc := range []struct {
		name, recorded string
		xid            int64
	}{
		{"cluster changed", "'another-cluster'", old},
		{"cluster changed, ids already passed", "'another-cluster'", 100},
		{"dump from before migration 0007", "NULL", old},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			dsn := pgtest.DSN(t)
			s, err := Open(ctx, dsn)
			if err != nil {
				t.Fatal(err)
			}
			logChange(t, s, tc.xid, "handled")
			logChange(t, s, tc.xid+1, "pending")
			if _, err := s.Pool.Exec(ctx, `UPDATE feed_epoch SET xid_offset = 0, system_identifier = `+tc.recorded); err != nil {
				t.Fatal(err)
			}
			s.Close()

			if s, err = Open(ctx, dsn); err != nil {
				t.Fatal(err)
			}
			head, err := s.FeedHead(ctx)
			if err != nil || head.XID != uint64(tc.xid)+1 {
				t.Fatalf("head after restore = %+v (%v), want the newest restored event", head, err)
			}
			setDoc(t, s, idxParent+"/posts/new", map[string]*pb.Value{"v": ival(1)})

			for _, c := range []struct {
				who  string
				from Cursor
				want string
			}{
				{"fresh consumer", head, "[new]"},
				{"consumer restored with the backup", Cursor{XID: uint64(tc.xid), Seq: 1}, "[pending new]"},
				{"consumer ahead of the backup", Cursor{XID: uint64(tc.xid) + 1_000_000, Seq: 9_999}, "[new]"},
			} {
				if got, _ := drain(t, s, c.from); fmt.Sprint(got) != c.want {
					t.Errorf("%s got %v, want %s", c.who, got, c.want)
				}
			}

			// Opening it again in the same cluster changes nothing.
			before, _ := s.FeedHead(ctx)
			s.Close()
			if s, err = Open(ctx, dsn); err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			var offset int64
			if err := s.Pool.QueryRow(ctx, `SELECT xid_offset FROM feed_epoch`).Scan(&offset); err != nil {
				t.Fatal(err)
			}
			if after, _ := s.FeedHead(ctx); after != before || offset != tc.xid+1+epochGap {
				t.Errorf("reopening moved the feed: head %+v -> %+v, offset %d", before, after, offset)
			}
		})
	}
}

func TestPruneChangesWorksInBatches(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	if _, err := s.Pool.Exec(ctx, `
		INSERT INTO changelog (xid, doc_name, collection_id, kind, at)
		SELECT '5'::xid8, 'old', 'posts', 'write', now() - interval '2 hours' FROM generate_series(1, $1)`,
		pruneBatch+1); err != nil {
		t.Fatal(err)
	}
	logChange(t, s, 6, "recent")
	if n, err := s.PruneChanges(ctx, MinChangeRetention); err != nil || n != pruneBatch+1 {
		t.Fatalf("pruned %d (%v), want %d", n, err, pruneBatch+1)
	}
	if got, _ := drain(t, s, Cursor{}); fmt.Sprint(got) != "[recent]" {
		t.Errorf("left %v, want [recent]", got)
	}
}
