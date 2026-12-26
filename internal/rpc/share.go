package rpc

import (
	"context"
	"sync"

	"github.com/omelas-tech/kor/internal/store"
)

// sharer lets listeners that ask the database the same thing at the same time
// share one answer. An office with one screen open on every desk is hundreds of
// identical queries for each document written.
//
// A caller only ever gets an answer whose reading began after it asked, so it
// sees at least what a query of its own would have: what is already running
// when it asks is of no use to it, and it waits for the next one.
type sharer struct {
	mu sync.Mutex
	m  map[string]*sharedKey
}

type sharedKey struct {
	running bool
	next    *flight // asked for and not begun
}

type flight struct {
	read func(context.Context) ([]*store.Doc, error)
	done chan struct{}
	docs []*store.Doc
	err  error
}

// do returns what read returns. The documents belong to every caller: nobody
// may change them.
func (s *sharer) do(ctx context.Context, key string, read func(context.Context) ([]*store.Doc, error)) ([]*store.Doc, error) {
	s.mu.Lock()
	if s.m == nil {
		s.m = map[string]*sharedKey{}
	}
	k := s.m[key]
	if k == nil {
		k = &sharedKey{}
		s.m[key] = k
	}
	if k.next == nil {
		k.next = &flight{read: read, done: make(chan struct{})}
	}
	f := k.next
	if !k.running {
		k.running = true
		// Not the caller's context: others may be waiting when it goes away.
		go s.run(context.WithoutCancel(ctx), key, k)
	}
	s.mu.Unlock()
	select {
	case <-f.done:
		return f.docs, f.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (s *sharer) run(ctx context.Context, key string, k *sharedKey) {
	for {
		s.mu.Lock()
		f := k.next
		k.next = nil
		if f == nil {
			delete(s.m, key)
			s.mu.Unlock()
			return
		}
		s.mu.Unlock()
		f.docs, f.err = f.read(ctx)
		close(f.done)
	}
}
