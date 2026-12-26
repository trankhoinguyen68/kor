package index

import (
	"slices"
	"strings"
	"testing"
)

func TestParseTTL(t *testing.T) {
	got, err := ParseTTL(strings.NewReader(`{"indexes": [], "fieldOverrides": [
		{"collectionGroup": "limits", "fieldPath": "expiresAt", "ttl": true, "indexes": []},
		{"collectionGroup": "logs", "fieldPath": "body", "indexes": []}]}`))
	if want := []TTL{{"limits", "expiresAt"}}; err != nil || !slices.Equal(got, want) {
		t.Fatalf("got %v, %v; want %v", got, err, want)
	}
}
