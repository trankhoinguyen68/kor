package store

import (
	"context"
	"crypto/rand"
	"maps"
	"sync"
	"time"

	pb "cloud.google.com/go/firestore/apiv1/firestorepb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Transactions follow the design's "no held Postgres snapshots" model:
// BeginTransaction allocates a server-side read-set; transactional reads are
// served at latest-committed state while recording (doc, update_time); Commit
// re-locks every read and written document with SELECT ... FOR UPDATE,
// verifies the recorded versions are unchanged, and applies the writes — or
// returns ABORTED so the SDK's RunTransaction retries. Queries are validated
// by running them again under a collection lock (txnquery.go).
const txnTTL = 5 * time.Minute

type txnEntry struct {
	reads   map[string]time.Time // doc name -> update_time at read (zero = missing)
	queries []queryRead
	created time.Time
	mode    lockMode
	reading sync.Mutex // one read at a time (txnread.go)
}

// lockMode says which of its reads a transaction locks (doclocks.go).
type lockMode int

const (
	lockContended lockMode = iota // documents that recently caused a conflict
	lockAll                       // a retry: everything it reads
	lockNone                      // an untrusted caller
)

type txnRegistry struct {
	mu       sync.Mutex
	m        map[string]*txnEntry
	unlocked int       // entries with mode lockNone
	swept    time.Time // last expiry sweep
}

// maxUnlockedTxns bounds what untrusted callers can keep open. No Firebase
// client SDK begins transactions; they commit with preconditions.
const maxUnlockedTxns = 10000

// errExpiredTxn is worded as Firestore words it: the server SDKs run the
// transaction again only if the message says "transaction has expired".
var errExpiredTxn = status.Error(codes.InvalidArgument, "The referenced transaction has expired or is no longer valid.")

// remove forgets a transaction. Callers hold r.mu.
func (r *txnRegistry) remove(id string) {
	if e, ok := r.m[id]; ok {
		if e.mode == lockNone {
			r.unlocked--
		}
		delete(r.m, id)
	}
}

func newID() []byte {
	id := make([]byte, 16)
	_, _ = rand.Read(id)
	return id
}

func (r *txnRegistry) begin(mode lockMode) (id []byte, expired []string, err error) {
	id = newID()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.m == nil {
		r.m = map[string]*txnEntry{}
	}
	// Lazy expiry sweep, at most once a second: a full walk on every call would
	// let a flood of transactions slow down everyone's.
	now := time.Now()
	if now.Sub(r.swept) > time.Second {
		r.swept = now
		for k, e := range r.m {
			if now.Sub(e.created) > txnTTL {
				r.remove(k)
				expired = append(expired, k)
			}
		}
	}
	if mode == lockNone {
		if r.unlocked >= maxUnlockedTxns {
			return nil, expired, status.Error(codes.ResourceExhausted, "too many open transactions")
		}
		r.unlocked++
	}
	r.m[string(id)] = &txnEntry{reads: map[string]time.Time{}, created: now, mode: mode}
	return id, expired, nil
}

func (r *txnRegistry) record(id []byte, reads map[string]time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.m[string(id)]
	if !ok {
		return errExpiredTxn
	}
	for name, t := range reads {
		// First read wins: the version the transaction logic actually saw.
		if _, seen := e.reads[name]; !seen {
			e.reads[name] = t
		}
	}
	return nil
}

func (r *txnRegistry) get(id []byte) (*txnEntry, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.m[string(id)]
	if !ok {
		return nil, errExpiredTxn
	}
	return e, nil
}

// versions is every document the transaction has seen, directly or as the
// result of a query, at the version it saw.
func (r *txnRegistry) versions(e *txnEntry) map[string]time.Time {
	r.mu.Lock()
	defer r.mu.Unlock()
	seen := maps.Clone(e.reads)
	for _, q := range e.queries {
		for _, d := range q.docs {
			if _, ok := seen[d.name]; !ok {
				seen[d.name] = d.updated
			}
		}
	}
	return seen
}

func (r *txnRegistry) mode(id []byte) lockMode {
	r.mu.Lock()
	defer r.mu.Unlock()
	if e, ok := r.m[string(id)]; ok {
		return e.mode
	}
	return lockNone
}

func (r *txnRegistry) take(id []byte) (*txnEntry, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.m[string(id)]
	if !ok {
		return nil, errExpiredTxn
	}
	r.remove(string(id))
	return e, nil
}

func (r *txnRegistry) drop(id []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.remove(string(id))
}

// BeginTxn starts a transaction and returns its opaque id.
func (s *Store) BeginTxn() []byte {
	id, _ := s.begin(lockContended)
	return id
}

// BeginRetryTxn starts a transaction that replaces an aborted one: it locks
// the documents it reads, so it cannot lose the same race again.
func (s *Store) BeginRetryTxn() []byte {
	id, _ := s.begin(lockAll)
	return id
}

// BeginUnlockedTxn starts a transaction that never makes others wait, for
// callers who are not trusted to. Only so many may be open at once.
func (s *Store) BeginUnlockedTxn() ([]byte, error) { return s.begin(lockNone) }

func (s *Store) begin(mode lockMode) ([]byte, error) {
	id, expired, err := s.txns.begin(mode)
	for _, owner := range expired {
		s.locks.release(owner)
	}
	return id, err
}

// LockTxnReads queues for the names the transaction has to lock. Call it before
// reading them.
func (s *Store) LockTxnReads(ctx context.Context, id []byte, names []string) {
	switch s.txns.mode(id) {
	case lockAll:
		s.lockNames(ctx, string(id), names)
	case lockContended:
		s.lockNames(ctx, string(id), s.locks.contended(names))
	}
}

// RollbackTxn discards a transaction.
func (s *Store) RollbackTxn(id []byte) {
	s.txns.drop(id)
	s.locks.release(string(id))
}

// CommitTxn atomically verifies the transaction's reads and applies writes.
// Version drift returns ABORTED, which Firestore SDKs retry automatically.
func (s *Store) CommitTxn(ctx context.Context, id []byte, ws []*pb.Write) ([]*pb.WriteResult, time.Time, error) {
	return s.CommitTxnGuarded(ctx, id, ws, nil)
}

// CommitTxnGuarded is CommitTxn with a guard (see CommitGuarded).
func (s *Store) CommitTxnGuarded(ctx context.Context, id []byte, ws []*pb.Write, guard Guard) ([]*pb.WriteResult, time.Time, error) {
	e, err := s.txns.take(id)
	if err != nil {
		return nil, time.Time{}, err
	}
	defer s.locks.release(string(id))
	s.lockWrites(ctx, string(id), ws)
	extraLocks := make([]string, 0, len(e.reads))
	for name := range e.reads {
		extraLocks = append(extraLocks, name)
	}
	return s.applyCommit(ctx, ws, extraLocks, e.reads, e.queries, guard, false)
}
