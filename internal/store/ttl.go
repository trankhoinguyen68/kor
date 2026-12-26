package store

import (
	"context"
	"fmt"
	"time"

	pb "cloud.google.com/go/firestore/apiv1/firestorepb"
	"github.com/jackc/pgx/v5"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/omelas-tech/kor/internal/value"
)

// TTLPolicy deletes the documents of a collection group once the timestamp in
// Field has passed. A document without the field, or with anything but a
// timestamp in it, never expires. As on Firestore, subcollections stay.
type TTLPolicy struct {
	CollectionID, Field string
}

// ttlBatch is how many expired documents are looked up at a time.
const ttlBatch = 500

// SetTTL adds or replaces the policy of a collection group.
func (s *Store) SetTTL(ctx context.Context, p TTLPolicy) error {
	if p.CollectionID == "" {
		return fmt.Errorf("store: ttl policy without a collection")
	}
	if _, err := value.ParseFieldPath(p.Field); err != nil {
		return fmt.Errorf("store: ttl policy on %s: %w", p.CollectionID, err)
	}
	if _, err := s.Pool.Exec(ctx, `INSERT INTO ttl_policies (collection_id, field_path) VALUES ($1, $2)
		ON CONFLICT (collection_id) DO UPDATE SET field_path = $2`, p.CollectionID, p.Field); err != nil {
		return fmt.Errorf("store: set ttl: %w", err)
	}
	return nil
}

// DropTTL removes a policy and reports whether there was one.
func (s *Store) DropTTL(ctx context.Context, collectionID string) (bool, error) {
	tag, err := s.Pool.Exec(ctx, `DELETE FROM ttl_policies WHERE collection_id = $1`, collectionID)
	if err != nil {
		return false, fmt.Errorf("store: drop ttl: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}

// TTLPolicies returns every policy, by collection.
func (s *Store) TTLPolicies(ctx context.Context) ([]TTLPolicy, error) {
	rows, err := s.Pool.Query(ctx, `SELECT collection_id, field_path FROM ttl_policies ORDER BY collection_id`)
	if err != nil {
		return nil, fmt.Errorf("store: ttl policies: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[TTLPolicy])
}

// DeleteExpired deletes what every policy says has expired by now and returns
// how many documents that was. The deletes are ordinary commits, so listeners,
// triggers and indexes see them.
func (s *Store) DeleteExpired(ctx context.Context, now time.Time) (int, error) {
	policies, err := s.TTLPolicies(ctx)
	if err != nil {
		return 0, err
	}
	total := 0
	for _, p := range policies {
		n, err := s.deleteExpired(ctx, p, now)
		total += n
		if err != nil {
			return total, fmt.Errorf("store: ttl of %s: %w", p.CollectionID, err)
		}
	}
	return total, nil
}

func (s *Store) deleteExpired(ctx context.Context, p TTLPolicy, now time.Time) (int, error) {
	path, err := value.ParseFieldPath(p.Field)
	if err != nil {
		return 0, err
	}
	// Where the timestamp sits in the stored JSON: maps nest under "m".
	var at []string
	for i, field := range path {
		if i > 0 {
			at = append(at, "m")
		}
		at = append(at, field)
	}
	at = append(at, "t")
	// Stored timestamps have a fixed width, so text order is time order.
	limit := now.UTC().Format("2006-01-02T15:04:05.000000Z")

	deleted, after := 0, ""
	for {
		rows, err := s.Pool.Query(ctx, `
			SELECT name, update_time FROM documents
			WHERE collection_id = $1 AND name > $2 AND (data #>> $3) COLLATE "C" <= $4
			ORDER BY name LIMIT $5`, p.CollectionID, after, at, limit, ttlBatch)
		if err != nil {
			return deleted, err
		}
		found, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (docVersion, error) {
			var d docVersion
			err := row.Scan(&d.name, &d.updated)
			return d, err
		})
		if err != nil {
			return deleted, err
		}
		for _, d := range found {
			// Only the version that was seen to be expired: the application may
			// have just extended it.
			_, _, err := s.Commit(ctx, []*pb.Write{{
				Operation: &pb.Write_Delete{Delete: d.name},
				CurrentDocument: &pb.Precondition{ConditionType: &pb.Precondition_UpdateTime{
					UpdateTime: timestamppb.New(d.updated)}},
			}})
			switch status.Code(err) {
			case codes.OK:
				deleted++
			case codes.FailedPrecondition, codes.NotFound:
			default:
				return deleted, err
			}
			after = d.name
		}
		if len(found) < ttlBatch {
			return deleted, nil
		}
	}
}
