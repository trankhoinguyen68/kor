package store

import (
	"context"
	"maps"
	"slices"
	"sync"
	"time"

	pb "cloud.google.com/go/firestore/apiv1/firestorepb"

	"github.com/omelas-tech/kor/internal/writes"
)

// Firestore's server SDKs count on pessimistic transactions: whoever reads a
// document first is served first and the others wait. Kor verifies versions at
// commit instead, so under heavy contention on one document the same
// transaction could lose every one of its attempts.
//
// So some reads take a lock, and every commit that writes a locked document
// queues behind the holder:
//   - a retry (the SDK names the attempt it replaces) locks all it reads;
//   - any transaction locks a document that just cost another one its attempt.
//     This covers code with its own retry loop around one-attempt transactions.
//
// A query locks its whole collection, under the same two conditions: what it
// depends on includes documents that do not exist yet.
//
// Everything else stays lock-free.
//
// The locks only decide who goes first. Correctness still rests on the version
// check at commit, so giving up on a lock is always safe: that is what happens
// on a deadlock, when the holder has kept the lock longer than lockPatience, or
// after lockWait in the queue. Patience matters: Firestore lets two transactions
// read one document at once, and code (or a test) may rely on both getting that
// far. They live in memory: several kord instances each order only their own.
const (
	lockPatience = 2 * time.Second  // how long one holder is waited for
	lockWait     = 20 * time.Second // how long the whole queue is waited for
	lockLease    = 30 * time.Second // after this a holder is taken for gone
	hotFor       = 30 * time.Second // how long a conflict keeps a document locking
)

type lockWaiter struct {
	owner   string
	granted chan struct{}
}

type docLock struct {
	owner string
	since time.Time
	queue []*lockWaiter
}

type docLocks struct {
	mu      sync.Mutex
	held    map[string]*docLock
	owned   map[string][]string       // owner -> documents it holds
	waiting map[string]map[string]int // owner -> documents it waits for
	hot     map[string]time.Time      // document -> until when reads of it lock
}

// conflict records that name changed under a transaction that had read it.
func (l *docLocks) conflict(name string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	if l.hot == nil {
		l.hot = map[string]time.Time{}
	}
	if len(l.hot) >= 4096 {
		maps.DeleteFunc(l.hot, func(_ string, until time.Time) bool { return now.After(until) })
	}
	l.hot[name] = now.Add(hotFor)
}

// contended returns the names a recent conflict was about.
func (l *docLocks) contended(names []string) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []string
	for _, name := range names {
		if until, ok := l.hot[name]; ok {
			if time.Now().Before(until) {
				out = append(out, name)
			} else {
				delete(l.hot, name)
			}
		}
	}
	return out
}

// queryLock is the name a lock on everything in a collection goes by. It is no
// document's name.
func queryLock(collectionID string) string { return "?" + collectionID }

// isHeld reports whether someone holds name.
func (l *docLocks) isHeld(name string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.held[name] != nil
}

func (l *docLocks) idle() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.held) == 0
}

// grant makes owner the holder of name. Callers hold l.mu.
func (l *docLocks) grant(lock *docLock, name, owner string) {
	lock.owner, lock.since = owner, time.Now()
	l.owned[owner] = append(l.owned[owner], name)
}

// wouldDeadlock reports whether the holder of name is, directly or through
// other waiters, waiting for owner. Callers hold l.mu.
func (l *docLocks) wouldDeadlock(owner, name string) bool {
	seen := map[string]bool{}
	next := []string{l.held[name].owner}
	for len(next) > 0 {
		o := next[len(next)-1]
		next = next[:len(next)-1]
		if o == owner {
			return true
		}
		if seen[o] {
			continue
		}
		seen[o] = true
		for doc := range l.waiting[o] {
			if lock := l.held[doc]; lock != nil {
				next = append(next, lock.owner)
			}
		}
	}
	return false
}

// acquire waits for name in arrival order. It returns without the lock rather
// than deadlock or wait forever.
func (l *docLocks) acquire(ctx context.Context, owner, name string) {
	l.mu.Lock()
	if l.held == nil {
		l.held, l.owned, l.waiting = map[string]*docLock{}, map[string][]string{}, map[string]map[string]int{}
	}
	lock := l.held[name]
	if lock == nil {
		lock = &docLock{}
		l.held[name] = lock
		l.grant(lock, name, owner)
		l.mu.Unlock()
		return
	}
	if time.Since(lock.since) >= lockLease {
		l.grant(lock, name, owner) // abandoned
		l.mu.Unlock()
		return
	}
	if lock.owner == owner || l.wouldDeadlock(owner, name) {
		l.mu.Unlock()
		return
	}
	w := &lockWaiter{owner: owner, granted: make(chan struct{})}
	lock.queue = append(lock.queue, w)
	if l.waiting[owner] == nil {
		l.waiting[owner] = map[string]int{}
	}
	l.waiting[owner][name]++
	l.mu.Unlock()

	deadline := time.Now().Add(lockWait)
	for {
		l.mu.Lock()
		until := lock.since.Add(lockPatience) // moves as the lock changes hands
		l.mu.Unlock()
		if deadline.Before(until) {
			until = deadline
		}
		timer := time.NewTimer(time.Until(until))
		done := false
		select {
		case <-w.granted:
			done = true
		case <-ctx.Done():
			done = true
		case <-timer.C:
		}
		timer.Stop()

		l.mu.Lock()
		i := slices.Index(lock.queue, w)
		if i >= 0 && !done && time.Since(lock.since) < lockPatience && time.Now().Before(deadline) {
			l.mu.Unlock()
			continue // the lock changed hands; wait on the new holder
		}
		if i >= 0 {
			lock.queue = slices.Delete(lock.queue, i, i+1)
		}
		if l.waiting[owner][name]--; l.waiting[owner][name] <= 0 {
			delete(l.waiting[owner], name)
			if len(l.waiting[owner]) == 0 {
				delete(l.waiting, owner)
			}
		}
		l.mu.Unlock()
		return
	}
}

// release hands every lock owner holds to the next in line.
func (l *docLocks) release(owner string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, name := range l.owned[owner] {
		lock := l.held[name]
		if lock == nil || lock.owner != owner {
			continue // taken over after its lease
		}
		if len(lock.queue) == 0 {
			delete(l.held, name)
			continue
		}
		w := lock.queue[0]
		lock.queue = lock.queue[1:]
		l.grant(lock, name, w.owner)
		close(w.granted)
	}
	delete(l.owned, owner)
}

// lockWrites queues for the documents ws touches that someone holds a lock on.
// The caller releases owner when the commit is over.
func (s *Store) lockWrites(ctx context.Context, owner string, ws []*pb.Write) {
	if s.locks.idle() {
		return
	}
	names := make([]string, 0, len(ws))
	for _, w := range ws {
		// A malformed write is reported by the commit itself. A verify write
		// changes nothing, so it need not wait for anyone.
		if _, verify := writes.VerifyName(w); verify {
			continue
		}
		if name, err := writes.TargetName(w); err == nil {
			names = append(names, name)
			// Writers do not exclude each other, so this one is only waited for.
			if p, err := ParseDocumentName(name); err == nil && s.locks.isHeld(queryLock(p.CollectionID)) {
				names = append(names, queryLock(p.CollectionID))
			}
		}
	}
	s.lockNames(ctx, owner, names)
}

// lockNames acquires in name order, so callers taking several do not deadlock
// each other.
func (s *Store) lockNames(ctx context.Context, owner string, names []string) {
	names = slices.Clone(names)
	slices.Sort(names)
	for _, name := range slices.Compact(names) {
		s.locks.acquire(ctx, owner, name)
	}
}
