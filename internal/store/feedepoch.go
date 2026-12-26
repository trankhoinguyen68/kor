package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// The feed's own transaction ids: Postgres's, plus the offset in feed_epoch
// (see migration 0007). Every comparison with changelog.xid must use these.
const (
	feedXID      = `(pg_current_xact_id()::text::bigint + (SELECT xid_offset FROM feed_epoch))::text::xid8`
	feedLowWater = `(pg_snapshot_xmin(pg_current_snapshot())::text::bigint + (SELECT xid_offset FROM feed_epoch))::text::xid8`
)

// epochGap is added when a database moves to another cluster. It is larger than
// any transaction id a cluster reaches in practice, so cursors saved after the
// backup was taken are left behind too.
const epochGap = int64(1) << 40

// checkFeedEpoch raises the feed offset when the database was restored into a
// different Postgres cluster, so that the restored events stay in the past and
// new ones come after every cursor handed out before.
func (s *Store) checkFeedEpoch(ctx context.Context) error {
	var cluster *string
	err := s.Pool.QueryRow(ctx, `SELECT system_identifier::text FROM pg_control_system()`).Scan(&cluster)
	var pgErr *pgconn.PgError
	if err != nil && !(errors.As(err, &pgErr) && pgErr.Code == "42501") {
		return fmt.Errorf("store: identify cluster: %w", err)
	}
	// Without the privilege, only events from the future give a restore away.

	err = pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		var offset, newest int64
		var recorded *string
		if err := tx.QueryRow(ctx,
			`SELECT xid_offset, system_identifier FROM feed_epoch FOR UPDATE`).Scan(&offset, &recorded); err != nil {
			return err
		}
		var future bool
		if err := tx.QueryRow(ctx, `
			SELECT coalesce(m::text::bigint, 0),
			       coalesce(m::text::bigint >= pg_snapshot_xmax(pg_current_snapshot())::text::bigint + $1, false)
			FROM (SELECT max(c.xid) AS m FROM changelog c) t`, offset).Scan(&newest, &future); err != nil {
			return err
		}
		moved := cluster != nil && recorded != nil && *cluster != *recorded
		if moved || future {
			offset = max(offset, newest) + epochGap
		} else if cluster == nil || recorded != nil {
			return nil
		}
		_, err := tx.Exec(ctx, `UPDATE feed_epoch
			SET xid_offset = $1, system_identifier = coalesce($2, system_identifier)`, offset, cluster)
		return err
	})
	if err != nil {
		return fmt.Errorf("store: feed epoch: %w", err)
	}
	return nil
}
