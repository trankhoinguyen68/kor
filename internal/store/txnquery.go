package store

import (
	"context"
	"fmt"
	"hash/fnv"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/omelas-tech/kor/internal/query"
)

// Queries inside transactions are validated, not locked while they are read: a
// transaction remembers what each query returned, and its commit runs the query
// again under an exclusive lock on the collection. Every writer takes that lock
// shared, so once the commit holds it no write to the collection is in flight
// and none can start until the commit ends. A different answer is ABORTED, and
// the SDK runs the transaction again.

// queryRead is one query a transaction ran and the answer it got.
type queryRead struct {
	q     *query.Query
	count bool // a count() aggregation: n is the answer, docs is unused
	upTo  int64
	n     int64
	docs  []docVersion // in result order
}

type docVersion struct {
	name    string
	updated time.Time
}

func (r *txnRegistry) recordQuery(id []byte, read queryRead) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.m[string(id)]
	if !ok {
		return errExpiredTxn
	}
	e.queries = append(e.queries, read)
	return nil
}

func checkTxnQuery(q *query.Query) error {
	if q.Nearest != nil {
		return status.Error(codes.Unimplemented, "kor: vector queries inside transactions are not supported")
	}
	if q.CollectionID == "" {
		return status.Error(codes.Unimplemented, "kor: queries without a collection id are not supported inside transactions")
	}
	return nil
}

// RunTxnQuery is RunQuery as part of a transaction.
func (s *Store) RunTxnQuery(ctx context.Context, id []byte, q *query.Query, yield func(*Doc) error) error {
	if err := checkTxnQuery(q); err != nil {
		return err
	}
	s.LockTxnReads(ctx, id, []string{queryLock(q.CollectionID)})
	var docs []*Doc
	read := queryRead{q: q}
	if err := s.txnView(ctx, id, func(tx pgx.Tx) error {
		if err := s.runQuery(ctx, tx, q, func(d *Doc) error {
			docs = append(docs, d)
			read.docs = append(read.docs, docVersion{d.Name, d.UpdateTime})
			return nil
		}); err != nil {
			return err
		}
		// Recorded before any result leaves, so a commit can never miss it.
		return s.txns.recordQuery(id, read)
	}); err != nil {
		return err
	}
	for _, d := range docs {
		if err := yield(d); err != nil {
			if err == ErrStop {
				return nil
			}
			return err
		}
	}
	return nil
}

// RunTxnCount is RunCount as part of a transaction.
func (s *Store) RunTxnCount(ctx context.Context, id []byte, q *query.Query, upTo int64) (int64, error) {
	if err := checkTxnQuery(q); err != nil {
		return 0, err
	}
	s.LockTxnReads(ctx, id, []string{queryLock(q.CollectionID)})
	var n int64
	err := s.txnView(ctx, id, func(tx pgx.Tx) error {
		var err error
		if n, err = s.runCount(ctx, tx, q, upTo); err != nil {
			return err
		}
		return s.txns.recordQuery(id, queryRead{q: q, count: true, upTo: upTo, n: n})
	})
	return n, err
}

// verifyQueries runs every recorded query again inside the commit's
// transaction. The caller holds the collection locks.
func (s *Store) verifyQueries(ctx context.Context, tx pgx.Tx, reads []queryRead) error {
	for _, r := range reads {
		same := true
		if r.count {
			n, err := s.runCount(ctx, tx, r.q, r.upTo)
			if err != nil {
				return err
			}
			same = n == r.n
		} else {
			i := 0
			if err := s.runQuery(ctx, tx, r.q, func(d *Doc) error {
				if i >= len(r.docs) || d.Name != r.docs[i].name || !d.UpdateTime.Equal(r.docs[i].updated) {
					same = false
					return ErrStop
				}
				i++
				return nil
			}); err != nil {
				return err
			}
			same = same && i == len(r.docs)
		}
		if !same {
			s.locks.conflict(queryLock(r.q.CollectionID))
			return status.Errorf(codes.Aborted,
				"transaction contention: the result of a query on %q changed", r.q.CollectionID)
		}
	}
	return nil
}

// Collection locks live in Postgres's two-key advisory space, apart from the
// single-key space of the per-document locks.
const collectionLockClass int32 = 0x6b6f72 // "kor"

// collectionLocks maps a lock key to whether it is wanted exclusively. Keys are
// by collection id, which covers collection-group queries; two collections with
// one id, or one hash, only wait for each other more than they need to.
type collectionLocks map[int32]bool

func (l collectionLocks) add(collectionID string, exclusive bool) {
	h := fnv.New32a()
	_, _ = h.Write([]byte(collectionID))
	k := int32(h.Sum32())
	l[k] = l[k] || exclusive
}

// acquire takes the locks in key order, which every commit does, so they cannot
// deadlock among themselves. then adds statements to run once they are held, in
// the same round trip.
func (l collectionLocks) acquire(ctx context.Context, tx pgx.Tx, then ...func(*pgx.Batch)) error {
	if len(l) == 0 {
		return nil
	}
	keys := make([]int32, 0, len(l))
	for k := range l {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	batch := &pgx.Batch{}
	for _, k := range keys {
		lock := "pg_advisory_xact_lock_shared"
		if l[k] {
			lock = "pg_advisory_xact_lock"
		}
		batch.Queue("SELECT "+lock+"($1::int4, $2::int4)", collectionLockClass, k)
	}
	for _, queue := range then {
		queue(batch)
	}
	if err := tx.SendBatch(ctx, batch).Close(); err != nil {
		return fmt.Errorf("store: collection locks: %w", err)
	}
	return nil
}
