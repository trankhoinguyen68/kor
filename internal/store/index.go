package store

import (
	"context"
	"fmt"
	"slices"
	"sync"

	pb "cloud.google.com/go/firestore/apiv1/firestorepb"
	"github.com/jackc/pgx/v5"

	"github.com/omelas-tech/kor/internal/index"
)

// Index registry and entry maintenance.
//
// The registry is empty by default, which makes every hook below a no-op: a
// deployment defining no indexes behaves exactly as it did before this existed
// and pays nothing for it. Indexes are opt-in, per collection.

type indexRegistry struct {
	mu     sync.RWMutex
	byColl map[string][]index.Def
	// ready is cached in memory: readiness changes only via MarkIndexReady or
	// a restart, and querying index_defs per query would put a database
	// round-trip on the hot path — which is precisely the cost this whole
	// feature exists to remove.
	ready map[int64]bool
	// known is every id in index_defs when the registry was filled, sorted. A
	// commit compares it with the table (see currentIndexes).
	known []int64
}

func (r *indexRegistry) forCollection(collectionID string) []index.Def {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.byColl[collectionID]
}

func (r *indexRegistry) readySet() map[int64]bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.ready
}

func (r *indexRegistry) markReady(id int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.ready == nil {
		r.ready = map[int64]bool{}
	}
	r.ready[id] = true
}

// SetIndexes replaces the in-memory registry and records each definition in
// index_defs.
//
// Registering does NOT backfill. Entries exist only for documents written
// afterwards, so a newly registered index is incomplete and must not serve
// reads until a backfill has run — an index-backed query over a partial index
// silently returns fewer documents than the collection holds, which is the
// worst failure available here. Readiness is tracked separately in index_defs
// (see MarkIndexReady / ReadyIndexes); registration alone never enables a read
// path.
func (s *Store) SetIndexes(ctx context.Context, defs []index.Def) error {
	byColl := map[string][]index.Def{}
	for _, d := range defs {
		if len(d.Fields) == 0 {
			return fmt.Errorf("store: index %q has no fields", d.Spec())
		}
		byColl[d.CollectionID] = append(byColl[d.CollectionID], d)
	}

	for _, d := range defs {
		if _, err := s.Pool.Exec(ctx, `
			INSERT INTO index_defs (index_id, collection_id, spec, is_group)
			VALUES ($1, $2, $3, $4)
			ON CONFLICT (index_id) DO NOTHING`,
			d.ID(), d.CollectionID, d.Spec(), d.Group); err != nil {
			return fmt.Errorf("store: register index %q: %w", d.Spec(), err)
		}
	}

	ready, err := s.ReadyIndexes(ctx)
	if err != nil {
		return fmt.Errorf("store: load index readiness: %w", err)
	}
	var known []int64
	if err := s.Pool.QueryRow(ctx, indexIDsSQL).Scan(&known); err != nil {
		return fmt.Errorf("store: load index ids: %w", err)
	}

	s.indexes.mu.Lock()
	s.indexes.byColl = byColl
	s.indexes.ready = ready
	s.indexes.known = known
	s.indexes.mu.Unlock()
	return nil
}

const indexIDsSQL = `SELECT ARRAY(SELECT index_id FROM index_defs ORDER BY index_id)`

func queryIndexIDs(ids *[]int64) func(*pgx.Batch) {
	return func(b *pgx.Batch) {
		b.Queue(indexIDsSQL).QueryRow(func(row pgx.Row) error { return row.Scan(ids) })
	}
}

// currentIndexes returns the definitions a commit has to maintain, by
// collection. ids are the ones registered now, read with the collection locks
// held: another process may have registered an index since the registry was
// filled, and a write that does not know of it would be missing from the index
// for good, because the backfill may already have passed that document.
func (s *Store) currentIndexes(ctx context.Context, tx pgx.Tx, ids []int64) (map[string][]index.Def, error) {
	s.indexes.mu.RLock()
	byColl, known := s.indexes.byColl, s.indexes.known
	s.indexes.mu.RUnlock()
	if slices.Equal(ids, known) {
		return byColl, nil
	}
	byColl, _, _, err := s.loadIndexes(ctx, tx)
	return byColl, err
}

// maxIndexEntry is how long an entry's key and document name may be together.
// Postgres refuses index rows over 2704 bytes; this leaves room for the rest of
// the row. A document with a longer entry goes to index_overflow instead, and
// the index serves nothing while it has one (see indexUsable).
const maxIndexEntry = 2650

func fitsIndex(keys [][]byte, name string) bool {
	for _, k := range keys {
		if len(k)+len(name) > maxIndexEntry {
			return false
		}
	}
	return true
}

// refreshIndexEntries rewrites one document's index entries inside the
// caller's transaction.
//
// Correctness rests on sharing that transaction with the document write. Split
// them, and a crash in between leaves entries describing values the document no
// longer has — an index-backed query would then return documents that do not
// match its own filters, which is far worse than being slow.
//
// The whole-document rewrite (delete all, insert current) is deliberate.
// Computing which indexes actually changed means diffing old and new values per
// definition, and getting that wrong strands a stale entry that stays invisible
// until a query returns something impossible. Delete-then-insert is always
// correct; narrowing it is an optimisation to make when a benchmark asks for it.
func refreshIndexEntries(ctx context.Context, tx pgx.Tx, defs []index.Def, name string, fields map[string]*pb.Value, deleted bool) error {
	if len(defs) == 0 {
		return nil
	}

	if _, err := tx.Exec(ctx, `
		WITH o AS (DELETE FROM index_overflow WHERE doc_name = $1)
		DELETE FROM index_entries WHERE doc_name = $1`, name); err != nil {
		return fmt.Errorf("store: clear index entries for %s: %w", name, err)
	}
	if deleted {
		return nil
	}

	for _, d := range defs {
		// Normally one key. An array-contains definition yields one per
		// distinct element, and none at all when an indexed field is missing:
		// Firestore omits such a document from the index entirely, which is why
		// an orderBy excludes documents lacking that field. Reproduced so
		// index-backed results match the general path exactly.
		keys := d.Keys(name, fields)
		if !fitsIndex(keys, name) {
			if _, err := tx.Exec(ctx, `
				INSERT INTO index_overflow (index_id, doc_name) VALUES ($1, $2)
				ON CONFLICT DO NOTHING`, d.ID(), name); err != nil {
				return fmt.Errorf("store: write index overflow %s/%s: %w", d.Spec(), name, err)
			}
			continue
		}
		for _, key := range keys {
			if _, err := tx.Exec(ctx, `
				INSERT INTO index_entries (index_id, key, doc_name) VALUES ($1, $2, $3)
				ON CONFLICT DO NOTHING`, d.ID(), key, name); err != nil {
				return fmt.Errorf("store: write index entry %s/%s: %w", d.Spec(), name, err)
			}
		}
	}
	return nil
}

// MarkIndexReady records that an index has been fully backfilled and may serve
// reads. Separate from registration on purpose: the gap between the two is
// exactly the window in which the index exists but is incomplete.
func (s *Store) MarkIndexReady(ctx context.Context, d index.Def) error {
	if _, err := s.Pool.Exec(ctx,
		`UPDATE index_defs SET ready_at = now() WHERE index_id = $1`, d.ID()); err != nil {
		return err
	}
	s.indexes.markReady(d.ID())
	return nil
}

const backfillBatch = 500

// BackfillIndex populates an index from the documents already stored, then
// marks it ready.
//
// Until this runs, an index holds entries only for documents written since it
// was registered — so it is missing most of the collection while looking
// perfectly healthy. Readiness is set only at the end, and only on success:
// a partial backfill must never leave an index eligible for reads.
//
// It works on a live server. Each batch reads and indexes its documents while no
// commit is writing the collection, and every commit after the first batch knows
// the index (see currentIndexes), so no write falls between the two.
func (s *Store) BackfillIndex(ctx context.Context, d index.Def) (int64, error) {
	n, err := s.BackfillIndexes(ctx, []index.Def{d})
	if err != nil {
		return 0, err
	}
	return n[0], nil
}

// BackfillIndexes is BackfillIndex for several indexes of one collection. The
// documents are read once for all of them, which is most of the work. It returns
// how many entries each has.
func (s *Store) BackfillIndexes(ctx context.Context, defs []index.Def) ([]int64, error) {
	if len(defs) == 0 {
		return nil, nil
	}
	coll := defs[0].CollectionID
	for _, d := range defs {
		if d.CollectionID != coll {
			return nil, fmt.Errorf("store: backfill: %s and %s are different collections", coll, d.CollectionID)
		}
		if _, err := s.Pool.Exec(ctx, `
			INSERT INTO index_defs (index_id, collection_id, spec, is_group)
			VALUES ($1, $2, $3, $4)
			ON CONFLICT (index_id) DO NOTHING`, d.ID(), d.CollectionID, d.Spec(), d.Group); err != nil {
			return nil, fmt.Errorf("store: register index %q: %w", d.Spec(), err)
		}
	}
	total := make([]int64, len(defs))
	after := ""
	for {
		n := 0
		if err := s.withCollection(ctx, coll, func(tx pgx.Tx) error {
			last, docs, entries, err := backfillPage(ctx, tx, defs, after)
			after, n = last, docs
			for i := range entries {
				total[i] += entries[i]
			}
			return err
		}); err != nil {
			return nil, fmt.Errorf("store: backfill %s: %w", coll, err)
		}
		if n < backfillBatch {
			break
		}
	}
	for _, d := range defs {
		// Entries of documents that no longer exist, left by an index that was
		// not maintained for a while.
		if _, err := s.Pool.Exec(ctx, `
			WITH o AS (DELETE FROM index_overflow e WHERE index_id = $1
				AND NOT EXISTS (SELECT 1 FROM documents d WHERE d.name = e.doc_name))
			DELETE FROM index_entries e WHERE index_id = $1
				AND NOT EXISTS (SELECT 1 FROM documents d WHERE d.name = e.doc_name)`, d.ID()); err != nil {
			return nil, fmt.Errorf("store: backfill clean-up: %w", err)
		}
		if err := s.MarkIndexReady(ctx, d); err != nil {
			return nil, err
		}
	}
	return total, nil
}

// backfillPage indexes the documents that follow after, and returns the last
// one's name, how many there were and how many entries they have in each index.
func backfillPage(ctx context.Context, tx pgx.Tx, defs []index.Def, after string) (last string, docs int, entries []int64, err error) {
	rows, err := tx.Query(ctx, `SELECT `+docColumns+` FROM documents
		WHERE collection_id = $1 AND name > $2 ORDER BY name LIMIT $3`, defs[0].CollectionID, after, backfillBatch)
	if err != nil {
		return after, 0, nil, err
	}
	defer rows.Close()
	var all []string
	names, long, keys := make([][]string, len(defs)), make([][]string, len(defs)), make([][][]byte, len(defs))
	for rows.Next() {
		doc, err := scanDoc(rows)
		if err != nil {
			return after, 0, nil, err
		}
		all = append(all, doc.Name)
		for i, d := range defs {
			ks := d.Keys(doc.Name, doc.Fields)
			if !fitsIndex(ks, doc.Name) {
				long[i] = append(long[i], doc.Name)
				continue
			}
			for _, k := range ks {
				keys[i], names[i] = append(keys[i], k), append(names[i], doc.Name)
			}
		}
	}
	if err := rows.Err(); err != nil || len(all) == 0 {
		return after, 0, nil, err
	}
	batch := &pgx.Batch{}
	for i, d := range defs {
		batch.Queue(`DELETE FROM index_entries WHERE index_id = $1 AND doc_name = ANY($2)`, d.ID(), all)
		batch.Queue(`DELETE FROM index_overflow WHERE index_id = $1 AND doc_name = ANY($2)`, d.ID(), all)
		batch.Queue(`INSERT INTO index_entries (index_id, key, doc_name)
			SELECT $1, k, n FROM unnest($2::bytea[], $3::text[]) AS e(k, n) ON CONFLICT DO NOTHING`, d.ID(), keys[i], names[i])
		batch.Queue(`INSERT INTO index_overflow (index_id, doc_name) SELECT $1, unnest($2::text[])`, d.ID(), long[i])
		entries = append(entries, int64(len(keys[i])))
	}
	if err := tx.SendBatch(ctx, batch).Close(); err != nil {
		return after, 0, nil, err
	}
	return all[len(all)-1], len(all), entries, nil
}

// indexUsable reports whether an index can answer a query, as the database has
// it now. The registry may be up to a reload old: the index may have been
// dropped since, or hold a document it cannot index.
func indexUsable(ctx context.Context, db querier, id int64) (bool, error) {
	var ok bool
	err := db.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM index_defs WHERE index_id = $1 AND ready_at IS NOT NULL)
		   AND NOT EXISTS (SELECT 1 FROM index_overflow WHERE index_id = $1)`, id).Scan(&ok)
	if err != nil {
		return false, fmt.Errorf("store: index state: %w", err)
	}
	return ok, nil
}

// ReadyIndexes returns the ids of indexes that have completed a backfill.
func (s *Store) ReadyIndexes(ctx context.Context) (map[int64]bool, error) {
	rows, err := s.Pool.Query(ctx,
		`SELECT index_id FROM index_defs WHERE ready_at IS NOT NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]bool{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// CountIndexEntries reports how many entries an index holds — the cheapest way
// to notice that a backfill never ran or a definition changed underneath one.
func (s *Store) CountIndexEntries(ctx context.Context, d index.Def) (int64, error) {
	var n int64
	err := s.Pool.QueryRow(ctx,
		`SELECT count(*) FROM index_entries WHERE index_id = $1`, d.ID()).Scan(&n)
	return n, err
}

// LoadIndexes rebuilds the in-memory registry from index_defs.
//
// Postgres is the source of truth at runtime, not a config file on the server:
// the CLI registers and backfills definitions, and kord picks them up here. That
// keeps the activation of an index — which must not happen before its backfill
// completes — a property of the database rather than of which file a process
// happened to read at boot.
//
// A malformed spec is skipped rather than fatal. Refusing to start because one
// row cannot be parsed would take the whole store down for a problem that costs
// only a missed optimisation.
func (s *Store) LoadIndexes(ctx context.Context) (int, error) {
	_, ready, bad, err := s.loadIndexes(ctx, s.Pool)
	if err != nil {
		return 0, err
	}
	if bad > 0 {
		return ready, fmt.Errorf("store: %d index definition(s) could not be parsed and were ignored", bad)
	}
	return ready, nil
}

func (s *Store) loadIndexes(ctx context.Context, db querier) (byColl map[string][]index.Def, nReady, bad int, err error) {
	rows, err := db.Query(ctx, `SELECT index_id, spec, ready_at IS NOT NULL FROM index_defs ORDER BY index_id`)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("store: load index defs: %w", err)
	}
	defer rows.Close()

	byColl = map[string][]index.Def{}
	ready := map[int64]bool{}
	var known []int64
	for rows.Next() {
		var id int64
		var spec string
		var isReady bool
		if err := rows.Scan(&id, &spec, &isReady); err != nil {
			return nil, 0, 0, err
		}
		known = append(known, id)
		d, err := index.ParseSpec(spec)
		if err != nil {
			bad++
			continue
		}
		byColl[d.CollectionID] = append(byColl[d.CollectionID], d)
		if isReady {
			ready[d.ID()] = true
		}
	}
	if err := rows.Err(); err != nil {
		return nil, 0, 0, err
	}

	s.indexes.mu.Lock()
	s.indexes.byColl = byColl
	s.indexes.ready = ready
	s.indexes.known = known
	s.indexes.mu.Unlock()
	return byColl, len(ready), bad, nil
}

// DropIndex removes a definition and every entry it produced.
//
// Both go in one transaction that holds the collection lock: a query sees the
// index whole or not at all, and no commit still adding entries is left behind.
func (s *Store) DropIndex(ctx context.Context, d index.Def) (int64, error) {
	var n int64
	err := s.withCollection(ctx, d.CollectionID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM index_entries WHERE index_id = $1`, d.ID())
		if err != nil {
			return fmt.Errorf("store: drop index entries: %w", err)
		}
		n = tag.RowsAffected()
		if _, err := tx.Exec(ctx, `
			WITH o AS (DELETE FROM index_overflow WHERE index_id = $1)
			DELETE FROM index_defs WHERE index_id = $1`, d.ID()); err != nil {
			return fmt.Errorf("store: drop index def: %w", err)
		}
		return nil
	})
	return n, err
}

// withCollection runs fn in a transaction while no commit is writing the
// collection.
func (s *Store) withCollection(ctx context.Context, collectionID string, fn func(pgx.Tx) error) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("store: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	locks := collectionLocks{}
	locks.add(collectionID, true)
	if err := locks.acquire(ctx, tx); err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// IndexStatus is one row of `kor index list`.
type IndexStatus struct {
	Spec    string
	Ready   bool
	Entries int64
	TooLong int64 // documents whose entry does not fit; the index is unused while there are any
}

// ListIndexes reports every registered definition with its entry count.
func (s *Store) ListIndexes(ctx context.Context) ([]IndexStatus, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT d.spec, d.ready_at IS NOT NULL,
		       (SELECT count(*) FROM index_entries e WHERE e.index_id = d.index_id),
		       (SELECT count(*) FROM index_overflow o WHERE o.index_id = d.index_id)
		FROM index_defs d ORDER BY d.collection_id, d.spec`)
	if err != nil {
		return nil, fmt.Errorf("store: list indexes: %w", err)
	}
	defer rows.Close()
	var out []IndexStatus
	for rows.Next() {
		var st IndexStatus
		if err := rows.Scan(&st.Spec, &st.Ready, &st.Entries, &st.TooLong); err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	return out, rows.Err()
}

// CollectionsWithDocuments lists the collections Kor actually holds.
//
// `kor index apply` uses this to avoid registering the whole of a project's
// firestore.indexes.json against a store serving a handful of collections.
// Every registered index costs work on every write to its collection, so an
// index for a collection Kor does not serve is pure write amplification.
func (s *Store) CollectionsWithDocuments(ctx context.Context) (map[string]bool, error) {
	rows, err := s.Pool.Query(ctx, `SELECT DISTINCT collection_id FROM documents`)
	if err != nil {
		return nil, fmt.Errorf("store: list collections: %w", err)
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			return nil, err
		}
		out[c] = true
	}
	return out, rows.Err()
}

// IndexedQueries counts queries served from index_entries rather than the
// general path. Exposed because "the index is registered" and "the index is
// being used" are different claims, and only the second one matters: a test or
// a dashboard that cannot tell them apart will report success while every query
// quietly falls back.
func (s *Store) IndexedQueries() int64 { return s.indexedQueries.Load() }

// IndexedMergedQueries counts index-served queries whose plan spanned more than
// one range, i.e. those that went through the k-way merge.
func (s *Store) IndexedMergedQueries() int64 { return s.indexedMerged.Load() }

// IndexedContainsQueries counts index-served queries served by an
// array-contains definition.
func (s *Store) IndexedContainsQueries() int64 { return s.indexedContains.Load() }

// DropCollection removes every document in a collection, along with its index
// entries.
//
// This exists because an import can go wrong — interrupted, or pointed at the
// wrong collection — and the only alternative is hand-written DELETE statements
// against a live database, which is how the wrong rows get removed.
//
// The work is batched and each batch is its own transaction. A single
// 43k-row DELETE is one long transaction holding locks the whole time and one
// large burst of WAL, which is precisely what filled the disk during the import
// this was written to undo. Batching lets WAL archive and recycle as it goes.
//
// Entries are removed before documents, in the same transaction: an index entry
// whose document is gone is unreachable, and a query that found it would fail
// rather than skip it.
func (s *Store) DropCollection(ctx context.Context, collectionID string, batch int, progress func(done int64)) (int64, error) {
	if collectionID == "" {
		return 0, fmt.Errorf("store: drop collection: empty collection id")
	}
	if batch <= 0 {
		batch = 2000
	}
	var total int64
	for {
		names, err := s.collectionBatch(ctx, collectionID, batch)
		if err != nil {
			return total, err
		}
		if len(names) == 0 {
			break
		}
		tx, err := s.Pool.Begin(ctx)
		if err != nil {
			return total, err
		}
		locks := collectionLocks{}
		locks.add(collectionID, false)
		if err := locks.acquire(ctx, tx); err != nil {
			_ = tx.Rollback(ctx)
			return total, err
		}
		if _, err := tx.Exec(ctx, `
			WITH o AS (DELETE FROM index_overflow WHERE doc_name = ANY($1))
			DELETE FROM index_entries WHERE doc_name = ANY($1)`, names); err != nil {
			_ = tx.Rollback(ctx)
			return total, fmt.Errorf("store: drop index entries: %w", err)
		}
		tag, err := tx.Exec(ctx, `DELETE FROM documents WHERE name = ANY($1)`, names)
		if err != nil {
			_ = tx.Rollback(ctx)
			return total, fmt.Errorf("store: drop documents: %w", err)
		}
		if err := tx.Commit(ctx); err != nil {
			return total, err
		}
		total += tag.RowsAffected()
		if progress != nil {
			progress(total)
		}
	}
	return total, nil
}

func (s *Store) collectionBatch(ctx context.Context, collectionID string, batch int) ([]string, error) {
	rows, err := s.Pool.Query(ctx,
		`SELECT name FROM documents WHERE collection_id = $1 ORDER BY name LIMIT $2`, collectionID, batch)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		names = append(names, n)
	}
	return names, rows.Err()
}

// CountCollection reports how many documents a collection holds.
func (s *Store) CountCollection(ctx context.Context, collectionID string) (int64, error) {
	var n int64
	err := s.Pool.QueryRow(ctx,
		`SELECT count(*) FROM documents WHERE collection_id = $1`, collectionID).Scan(&n)
	return n, err
}
