package e2e

import (
	"context"
	"sync"
	"testing"

	"cloud.google.com/go/firestore"
)

// TestTransactionContention: many transactions on one document all get through
// with the SDK's default five attempts, as they do on Firestore.
func TestTransactionContention(t *testing.T) {
	startKord(t)
	ctx := context.Background()
	client := newClient(t)
	ref := client.Collection("funds").Doc("cash")
	if _, err := ref.Set(ctx, map[string]any{"n": 0}); err != nil {
		t.Fatal(err)
	}

	const workers = 25
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := client.RunTransaction(ctx, func(_ context.Context, tx *firestore.Transaction) error {
				snap, err := tx.Get(ref)
				if err != nil {
					return err
				}
				n, err := snap.DataAt("n")
				if err != nil {
					return err
				}
				return tx.Update(ref, []firestore.Update{{Path: "n", Value: n.(int64) + 1}})
			})
			if err != nil {
				t.Errorf("transaction: %v", err)
			}
		}()
	}
	wg.Wait()

	snap, err := ref.Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := snap.DataAt("n"); n != int64(workers) {
		t.Fatalf("n = %v, want %d", n, workers)
	}
}
