package e2e

import (
	"context"
	"sync"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
)

// TestTransactionQueryContention: transactions that contend only through a query
// (the next number is one more than the highest) all get through with the SDK's
// default five attempts, as those contending on one document do.
func TestTransactionQueryContention(t *testing.T) {
	startKord(t)
	ctx := context.Background()
	client := newClient(t)
	c := client.Collection("receipts")

	const workers = 80
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := client.RunTransaction(ctx, func(_ context.Context, tx *firestore.Transaction) error {
				last, err := tx.Documents(c.OrderBy("no", firestore.Desc).Limit(1)).GetAll()
				if err != nil {
					return err
				}
				time.Sleep(60 * time.Millisecond) // what real code does between its read and its write
				no := int64(1)
				if len(last) > 0 {
					no = last[0].Data()["no"].(int64) + 1
				}
				return tx.Create(c.NewDoc(), map[string]any{"no": no})
			})
			if err != nil {
				t.Errorf("transaction: %v", err)
			}
		}()
	}
	wg.Wait()

	docs, err := c.OrderBy("no", firestore.Asc).Documents(ctx).GetAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(docs) != workers {
		t.Fatalf("%d documents, want %d", len(docs), workers)
	}
	for i, d := range docs {
		if no := d.Data()["no"]; no != int64(i+1) {
			t.Fatalf("number %d is %v", i+1, no)
		}
	}
}
