package store

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
)

// numbered is what the migrations were called while schema_migrations recorded
// only a number, their position in this list.
var numbered = []string{
	"0001_init.sql", "0002_index_entries.sql", "0003_containment_exclusions.sql",
	"0004_changelog.sql", "0005_changelog_images.sql", "0006_document_vectors.sql",
	"0007_feed_epoch.sql", "0008_index_overflow.sql",
}

const migrationLock int64 = 0x6b6f726d // "korm"

func (s *Store) migrate(ctx context.Context) error {
	entries, err := migrationsFS.ReadDir("migrations")
	if err != nil {
		return err
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	slices.Sort(names)
	return s.applyMigrations(ctx, names, func(name string) (string, error) {
		b, err := migrationsFS.ReadFile("migrations/" + name)
		return string(b), err
	})
}

// applyMigrations runs the migrations the database has not had, by name: two
// branches that both add a file must not shadow each other's.
func (s *Store) applyMigrations(ctx context.Context, names []string, read func(string) (string, error)) error {
	conn, err := s.Pool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("store: connect: %w", err)
	}
	defer conn.Release()
	// kord and the kor command may start at the same moment.
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, migrationLock); err != nil {
		return fmt.Errorf("store: migration lock: %w", err)
	}
	defer func() {
		_, _ = conn.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock($1)`, migrationLock)
	}()

	if _, err := conn.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version int PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now());
		ALTER TABLE schema_migrations ADD COLUMN IF NOT EXISTS name text`); err != nil {
		return fmt.Errorf("store: init migrations table: %w", err)
	}
	for i, name := range numbered {
		if _, err := conn.Exec(ctx,
			`UPDATE schema_migrations SET name = $2 WHERE version = $1 AND name IS NULL`, i+1, name); err != nil {
			return fmt.Errorf("store: name migrations: %w", err)
		}
	}

	rows, err := conn.Query(ctx, `SELECT version, coalesce(name, '') FROM schema_migrations`)
	if err != nil {
		return fmt.Errorf("store: read migrations: %w", err)
	}
	applied := map[string]bool{}
	last, unknown := 0, []string{}
	var version int
	var name string
	if _, err := pgx.ForEachRow(rows, []any{&version, &name}, func() error {
		applied[name] = true
		last = max(last, version)
		if !slices.Contains(names, name) {
			unknown = append(unknown, strings.TrimSpace(strconv.Itoa(version)+" "+name))
		}
		return nil
	}); err != nil {
		return fmt.Errorf("store: read migrations: %w", err)
	}
	if len(unknown) > 0 {
		return fmt.Errorf("store: the database was upgraded by a newer kord (migrations %s): run that version, or restore a backup taken before the upgrade",
			strings.Join(unknown, ", "))
	}

	for _, name := range names {
		if applied[name] {
			continue
		}
		sql, err := read(name)
		if err != nil {
			return err
		}
		last++
		if err := pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, sql); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `INSERT INTO schema_migrations (version, name) VALUES ($1, $2)`, last, name)
			return err
		}); err != nil {
			return fmt.Errorf("store: migration %s: %w", name, err)
		}
	}
	return nil
}
