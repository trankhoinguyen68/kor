package value

import "testing"

// recursiveDelete on a collection bounds the range with the smallest id, which
// must sort before every real id, including ones below '_' in ASCII.
func TestMinIDSortsFirst(t *testing.T) {
	lo := "projects/p/databases/d/documents/users/" + minID
	for _, id := range []string{"0", "Abc", "abc"} {
		name := "projects/p/databases/d/documents/users/" + id
		if CompareResourceNames(lo, name) >= 0 || CompareResourceNames(name, lo) <= 0 {
			t.Errorf("minID does not sort before %q", id)
		}
	}
}
