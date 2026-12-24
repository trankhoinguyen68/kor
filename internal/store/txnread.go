package store

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Everything a Firestore transaction reads fits together: no other commit can
// be seen half-way through. Kor holds no snapshot between requests, so each
// read checks, in its own snapshot, that everything read before it still
// stands, and aborts the transaction if not. Without that, code that reads a
// counter and then the record the counter points at can meet a state that never
// existed, and fail with an error of its own instead of being run again.

// txnView runs read in a snapshot that agrees with the transaction's earlier
// reads. read records what it saw before returning.
func (s *Store) txnView(ctx context.Context, id []byte, read func(tx pgx.Tx) error) error {
	e, err := s.txns.get(id)
	if err != nil {
		return err
	}
	// The SDKs may send several reads of one transaction at once; one at a
	// time, so each is checked against the ones before it.
	e.reading.Lock()
	defer e.reading.Unlock()

	tx, err := s.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return fmt.Errorf("store: transaction read: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if name, err := unchanged(ctx, tx, s.txns.versions(e)); err != nil {
		return err
	} else if name != "" {
		s.locks.conflict(name)
		s.locks.release(string(id)) // doomed: do not keep others waiting
		return status.Errorf(codes.Aborted, "transaction contention: %q changed after it was read", name)
	}
	return read(tx)
}

// unchanged checks that each document is still at the given version (the zero
// time stands for a document that did not exist) and names one that is not.
func unchanged(ctx context.Context, tx pgx.Tx, seen map[string]time.Time) (string, error) {
	if len(seen) == 0 {
		return "", nil
	}
	names := make([]string, 0, len(seen))
	for name := range seen {
		names = append(names, name)
	}
	rows, err := tx.Query(ctx, `SELECT name, update_time FROM documents WHERE name = ANY($1)`, names)
	if err != nil {
		return "", fmt.Errorf("store: transaction read: %w", err)
	}
	now := make(map[string]time.Time, len(seen))
	var name string
	var updated time.Time
	if _, err := pgx.ForEachRow(rows, []any{&name, &updated}, func() error {
		now[name] = updated
		return nil
	}); err != nil {
		return "", fmt.Errorf("store: transaction read: %w", err)
	}
	for name, t := range seen {
		if !now[name].Equal(t) {
			return name, nil
		}
	}
	return "", nil
}

// TxnGet is GetDocuments as part of a transaction.
func (s *Store) TxnGet(ctx context.Context, id []byte, names []string) (map[string]*Doc, error) {
	var docs map[string]*Doc
	err := s.txnView(ctx, id, func(tx pgx.Tx) error {
		var err error
		if docs, err = getDocuments(ctx, tx, names); err != nil {
			return err
		}
		reads := make(map[string]time.Time, len(names))
		for _, name := range names {
			var readAt time.Time // zero = missing at read time
			if doc, ok := docs[name]; ok {
				readAt = doc.UpdateTime
			}
			reads[name] = readAt
		}
		return s.txns.record(id, reads)
	})
	return docs, err
}
