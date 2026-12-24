package e2e

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"cloud.google.com/go/firestore"
	"google.golang.org/api/iterator"
)

// A transaction reads a query, something else writes before it commits, and
// only a write that changes the query's answer makes it run again.
func TestTransactionQueryValidation(t *testing.T) {
	startKord(t)
	client := newClient(t)
	ctx := context.Background()

	for _, tc := range []struct {
		name     string
		write    func(c *firestore.CollectionRef) error
		attempts int
	}{
		{"a matching document appears", func(c *firestore.CollectionRef) error {
			_, err := c.Doc("new").Set(ctx, map[string]any{"g": 1})
			return err
		}, 2},
		{"a result changes", func(c *firestore.CollectionRef) error {
			_, err := c.Doc("in").Update(ctx, []firestore.Update{{Path: "v", Value: 2}})
			return err
		}, 2},
		{"a result is deleted", func(c *firestore.CollectionRef) error {
			_, err := c.Doc("in").Delete(ctx)
			return err
		}, 2},
		{"an unrelated document changes", func(c *firestore.CollectionRef) error {
			_, err := c.Doc("out").Update(ctx, []firestore.Update{{Path: "v", Value: 2}})
			return err
		}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := client.Collection("txq" + client.Collection("ids").NewDoc().ID)
			for id, g := range map[string]int{"in": 1, "out": 2} {
				if _, err := c.Doc(id).Set(ctx, map[string]any{"g": g, "v": 1}); err != nil {
					t.Fatal(err)
				}
			}
			attempts := 0
			err := client.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
				attempts++
				if _, err := tx.Documents(c.Where("g", "==", 1)).GetAll(); err != nil {
					return err
				}
				if attempts == 1 {
					if err := tc.write(c); err != nil {
						return err
					}
				}
				return tx.Set(c.Doc("result"), map[string]any{"ok": true})
			})
			if err != nil {
				t.Fatal(err)
			}
			if attempts != tc.attempts {
				t.Errorf("attempts = %d, want %d", attempts, tc.attempts)
			}
		})
	}
}

// Many callers create a document only if a query finds none: exactly one may.
func TestTransactionQueryCreatesOnce(t *testing.T) {
	startKord(t)
	client := newClient(t)
	ctx := context.Background()
	users := client.Collection("users")

	var wg sync.WaitGroup
	errs := make(chan error, 12)
	for i := range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- client.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
				it := tx.Documents(users.Where("email", "==", "a@b.c").Limit(1))
				defer it.Stop()
				_, err := it.Next()
				if errors.Is(err, iterator.Done) {
					return tx.Set(users.Doc(fmt.Sprintf("u%d", i)), map[string]any{"email": "a@b.c"})
				}
				return err
			}, firestore.MaxAttempts(20))
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Error(err)
		}
	}
	docs, err := users.Documents(ctx).GetAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(docs) != 1 {
		t.Errorf("%d users created, want 1", len(docs))
	}
}
