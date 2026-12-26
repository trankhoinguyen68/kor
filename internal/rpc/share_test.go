package rpc

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/omelas-tech/kor/internal/store"
)

// TestSharerNeverAnswersFromBefore: whatever a caller gets was read after it
// asked, and callers asking together share reads.
func TestSharerNeverAnswersFromBefore(t *testing.T) {
	var s sharer
	var version, reads atomic.Int64
	read := func(context.Context) ([]*store.Doc, error) {
		reads.Add(1)
		v := version.Load()
		time.Sleep(time.Millisecond)
		return []*store.Doc{{UpdateTime: time.Unix(v, 0)}}, nil
	}
	const callers, rounds = 50, 40
	var wg sync.WaitGroup
	for range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range rounds {
				wrote := version.Add(1)
				docs, err := s.do(context.Background(), "k", read)
				if err != nil || docs[0].UpdateTime.Unix() < wrote {
					t.Errorf("wrote %d, read %v %v", wrote, docs, err)
				}
			}
		}()
	}
	wg.Wait()
	if n := reads.Load(); n > callers*rounds/2 {
		t.Errorf("%d reads for %d calls", n, callers*rounds)
	}
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		s.mu.Lock()
		left := len(s.m)
		s.mu.Unlock()
		if left == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d keys left behind", left)
		}
	}
}

// TestSharerOutlivesItsFirstCaller: the one who started a read going away does
// not take the answer from the others.
func TestSharerOutlivesItsFirstCaller(t *testing.T) {
	var s sharer
	ctx, cancel := context.WithCancel(context.Background())
	started, release := make(chan struct{}), make(chan struct{})
	first := make(chan error, 1)
	go func() {
		_, err := s.do(ctx, "k", func(ctx context.Context) ([]*store.Doc, error) {
			close(started)
			<-release
			return nil, ctx.Err()
		})
		first <- err
	}()
	<-started
	second := make(chan error, 1)
	go func() {
		_, err := s.do(context.Background(), "k", func(ctx context.Context) ([]*store.Doc, error) { return nil, ctx.Err() })
		second <- err
	}()
	cancel()
	if err := <-first; err != context.Canceled {
		t.Errorf("first: %v", err)
	}
	close(release)
	if err := <-second; err != nil {
		t.Errorf("second: %v", err)
	}
}
