package store

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

// ListDocumentIDs returns, in order, the ids of the documents directly in the
// collection whose names start with prefix ("<parent>/<collection>/"), after
// the id `after`. With missing, it also returns ids that have no document of
// their own but do have documents below them, as listDocuments() shows.
func (s *Store) ListDocumentIDs(ctx context.Context, prefix, after string, limit int, missing bool) ([]string, error) {
	// Names under prefix sort between it and the same prefix ending in the
	// byte after "/", in the columns' "C" collation.
	end := strings.TrimSuffix(prefix, "/") + "0"
	source := `SELECT doc_id AS id FROM documents WHERE name >= $1 AND name < $2 AND strpos(substr(name, length($1) + 1), '/') = 0`
	if missing {
		source = `SELECT DISTINCT split_part(substr(name, length($1) + 1), '/', 1) COLLATE "C" AS id FROM documents WHERE name >= $1 AND name < $2`
	}
	rows, err := s.Pool.Query(ctx,
		`SELECT id FROM (`+source+`) d WHERE id > $3 ORDER BY id LIMIT $4`, prefix, end, after, limit)
	if err != nil {
		return nil, fmt.Errorf("store: list documents: %w", err)
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// ListCollectionIDs returns, in order, the ids of the collections directly
// under parent that hold a document at any depth. A collection whose documents
// were all deleted is not listed; one with only documents below missing
// documents is, or a backup or recursive delete that starts from the list
// would skip them.
//
// It walks the primary key, one probe per collection, however many documents
// each holds. The collections table from the first migration is no longer read
// or written: it recorded neither case.
func (s *Store) ListCollectionIDs(ctx context.Context, parent string) ([]string, error) {
	// Every name in collection c starts with "<parent>/c/", and "0" is the byte
	// after "/", so "<parent>/c0" is the first possible name past it.
	rows, err := s.Pool.Query(ctx, `
		WITH RECURSIVE walk AS (
			SELECT (SELECT name FROM documents WHERE name >= $1 AND name < $2 ORDER BY name LIMIT 1) AS name
			UNION ALL
			SELECT (SELECT d.name FROM documents d
				WHERE d.name >= $1 || split_part(substr(walk.name, length($1) + 1), '/', 1) || '0' AND d.name < $2
				ORDER BY d.name LIMIT 1)
			FROM walk WHERE walk.name IS NOT NULL
		)
		SELECT split_part(substr(name, length($1) + 1), '/', 1) COLLATE "C" AS id
		FROM walk WHERE name IS NOT NULL ORDER BY id`, parent+"/", parent+"0")
	if err != nil {
		return nil, fmt.Errorf("store: list collections: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("store: list collections: %w", err)
	}
	return ids, nil
}
