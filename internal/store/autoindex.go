package store

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/omelas-tech/kor/internal/index"
	"github.com/omelas-tech/kor/internal/query"
)

// Firestore indexes every field by itself, so an application's
// firestore.indexes.json lists only its composite indexes, and a query such as
// orderBy("createdAt").limit(50) relies on one nobody wrote down. Here that
// query reads the whole collection. Rather than index every field of every
// document, which most queries never use, kord builds the index a query needs
// once that query has shown it costs something.

const (
	// autoIndexScan is how many documents a query has to read, and
	// autoIndexWaste how many times more than it returns, to count as needing
	// an index.
	autoIndexScan  = 5000
	autoIndexWaste = 10
	// autoIndexAfter is how many such queries it takes: one report somebody ran
	// once is not worth work on every write.
	autoIndexAfter = 3
	// autoIndexMax bounds the definitions a collection can have before kord
	// stops adding to them.
	autoIndexMax = 40
	// autoIndexShapes bounds what is remembered. Field paths may come from
	// document data (`totals.<id>`), which has no end of shapes.
	autoIndexShapes = 1000
)

type autoIndex struct {
	mu   sync.Mutex
	on   bool
	seen map[string]int
	todo chan index.Def
}

// AutoIndex builds indexes for expensive queries until ctx ends.
func (s *Store) AutoIndex(ctx context.Context, log *slog.Logger) {
	a := &s.auto
	a.mu.Lock()
	a.on, a.seen, a.todo = true, map[string]int{}, make(chan index.Def, 100)
	a.mu.Unlock()
	for {
		select {
		case <-ctx.Done():
			return
		case d := <-a.todo:
			start := time.Now()
			log.Info("building an index for a query that reads the whole collection", "index", d.Spec())
			n, err := s.BackfillIndex(ctx, d)
			if err == nil {
				_, err = s.LoadIndexes(ctx)
			}
			if err != nil {
				if ctx.Err() == nil {
					log.Warn("building an index", "index", d.Spec(), "err", err)
				}
			} else {
				log.Info("index ready", "index", d.Spec(), "entries", n, "took", time.Since(start).Round(time.Millisecond))
			}
			a.mu.Lock()
			delete(a.seen, d.Spec())
			a.mu.Unlock()
		}
	}
}

// noteScan records that q read scanned documents to return some of them.
func (s *Store) noteScan(q *query.Query, scanned, returned int) {
	if scanned < autoIndexScan || scanned < autoIndexWaste*returned {
		return
	}
	a := &s.auto
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.on {
		return
	}
	d, ok := index.Suggest(q)
	if !ok {
		return
	}
	defs := s.indexes.forCollection(d.CollectionID)
	if s.indexes.readySet()[d.ID()] || len(defs) >= autoIndexMax {
		return
	}
	spec := d.Spec()
	if _, ok := a.seen[spec]; !ok && len(a.seen) >= autoIndexShapes {
		a.seen = map[string]int{}
	}
	a.seen[spec]++
	if a.seen[spec] == autoIndexAfter {
		select {
		case a.todo <- d:
		default:
			delete(a.seen, spec)
		}
	}
}
