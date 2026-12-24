package e2e

import (
	"context"
	"testing"

	"cloud.google.com/go/firestore"
)

// TestTransactionReadsAgree: a commit that lands between two reads of one
// transaction is never half visible; the transaction is run again.
func TestTransactionReadsAgree(t *testing.T) {
	startKord(t)
	ctx := context.Background()
	client := newClient(t)
	counter, record := client.Doc("v/counter"), client.Doc("v/record-1")
	if _, err := counter.Set(ctx, map[string]any{"last": 0}); err != nil {
		t.Fatal(err)
	}

	attempts := 0
	err := client.RunTransaction(ctx, func(_ context.Context, tx *firestore.Transaction) error {
		attempts++
		c, err := tx.Get(counter)
		if err != nil {
			return err
		}
		last, err := c.DataAt("last")
		if err != nil {
			return err
		}
		if attempts == 1 {
			// Someone else takes number 1 before this transaction looks it up.
			batch := client.Batch()
			batch.Set(counter, map[string]any{"last": 1})
			batch.Set(record, map[string]any{"no": 1})
			if _, err := batch.Commit(ctx); err != nil {
				return err
			}
		}
		refs, err := tx.GetAll([]*firestore.DocumentRef{record})
		if err != nil {
			return err
		}
		if last.(int64) == 0 && refs[0].Exists() {
			t.Error("saw the record of a number the counter had not reached")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if attempts != 2 {
		t.Fatalf("attempts = %d, want 2", attempts)
	}
}
