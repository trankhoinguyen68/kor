package store

import (
	"context"
	"fmt"
	"strings"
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
