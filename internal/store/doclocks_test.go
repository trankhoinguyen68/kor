package store

import (
	"context"
	"slices"
	"testing"
	"time"
)

func queued(l *docLocks, name string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	if lock := l.held[name]; lock != nil {
		return len(lock.queue)
	}
	return 0
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); !ok(); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("timed out waiting for " + what)
		}
	}
}

func TestDocLocksServeInArrivalOrder(t *testing.T) {
	var l docLocks
	ctx := context.Background()
	l.acquire(ctx, "a", "doc")
	l.acquire(ctx, "a", "doc") // already held: returns at once

	got := make(chan string)
	for i, owner := range []string{"b", "c", "d"} {
		go func() {
			l.acquire(ctx, owner, "doc")
			got <- owner
		}()
		waitFor(t, "the queue", func() bool { return queued(&l, "doc") == i+1 })
	}
	var order []string
	for _, holder := range []string{"a", "b", "c"} {
		l.release(holder)
		order = append(order, <-got)
	}
	l.release("d")
	if !slices.Equal(order, []string{"b", "c", "d"}) {
		t.Fatalf("served %v", order)
	}
	if !l.idle() || len(l.owned) != 0 || len(l.waiting) != 0 {
		t.Fatalf("state left behind: %v %v %v", l.held, l.owned, l.waiting)
	}
}

func TestDocLocksDoNotDeadlock(t *testing.T) {
	var l docLocks
	ctx := context.Background()
	l.acquire(ctx, "a", "x")
	l.acquire(ctx, "b", "y")
	done := make(chan struct{})
	go func() {
		l.acquire(ctx, "a", "y")
		close(done)
	}()
	waitFor(t, "a to queue", func() bool { return queued(&l, "y") == 1 })

	l.acquire(ctx, "b", "x") // would close the cycle: returns without the lock
	l.release("b")
	<-done
	l.release("a")
	if !l.idle() || len(l.waiting) != 0 {
		t.Fatalf("state left behind: %v %v", l.held, l.waiting)
	}
}

func TestDocLocksWaiterGivesUp(t *testing.T) {
	var l docLocks
	l.acquire(context.Background(), "a", "doc")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	l.acquire(ctx, "b", "doc")
	if queued(&l, "doc") != 0 {
		t.Fatal("the cancelled waiter is still queued")
	}
	l.release("a")
	if !l.idle() {
		t.Fatal("lock left behind")
	}
}

func TestDocLocksRememberConflicts(t *testing.T) {
	var l docLocks
	if got := l.contended([]string{"a"}); got != nil {
		t.Fatalf("contended %v before any conflict", got)
	}
	l.conflict("a")
	if got := l.contended([]string{"a", "b"}); !slices.Equal(got, []string{"a"}) {
		t.Fatalf("contended %v", got)
	}
	l.hot["a"] = time.Now().Add(-time.Second)
	if got := l.contended([]string{"a"}); got != nil || len(l.hot) != 0 {
		t.Fatalf("still contended: %v %v", got, l.hot)
	}
}

// A holder that does not move on is not waited for, and keeps the lock.
func TestDocLocksPatienceRunsOut(t *testing.T) {
	var l docLocks
	ctx := context.Background()
	l.acquire(ctx, "a", "doc")
	l.held["doc"].since = time.Now().Add(-lockPatience + 50*time.Millisecond)
	start := time.Now()
	l.acquire(ctx, "b", "doc")
	if d := time.Since(start); d < 20*time.Millisecond || d > time.Second {
		t.Fatalf("waited %v", d)
	}
	if l.held["doc"].owner != "a" || queued(&l, "doc") != 0 || len(l.waiting) != 0 {
		t.Fatalf("state: owner %q, queue %d, waiting %v", l.held["doc"].owner, queued(&l, "doc"), l.waiting)
	}
	l.release("b") // holds nothing
	l.release("a")
	if !l.idle() {
		t.Fatal("lock left behind")
	}
}
