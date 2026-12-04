// Package keysettest walks the pages of a keyset-paginated list in tests.
package keysettest

import "testing"

// maxPages bounds a walk, so that a cursor that never ends fails the test
// instead of hanging it.
const maxPages = 1000

// Pages follows next cursors from the first page ("") to the last and
// returns the row IDs in the order the pages gave them. It fails the test
// when a row comes twice or the walk does not end.
func Pages(t testing.TB, fetch func(cursor string) (ids []string, next string)) []string {
	t.Helper()
	var out []string
	seen := map[string]bool{}
	cursor := ""
	for i := 0; i < maxPages; i++ {
		ids, next := fetch(cursor)
		for _, id := range ids {
			if seen[id] {
				t.Fatalf("row %s came twice (page %d)", id, i+1)
			}
			seen[id] = true
			out = append(out, id)
		}
		if next == "" {
			return out
		}
		cursor = next
	}
	t.Fatalf("the list did not end after %d pages", maxPages)
	return out
}

// Equal fails the test when got and want differ.
func Equal(t testing.TB, name string, got, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s: %d rows, want %d\n got  %v\n want %v", name, len(got), len(want), got, want)
	}
	for i := range got {
		if got[i] != want[i] {
			t.Fatalf("%s: row %d is %s, want %s\n got  %v\n want %v", name, i, got[i], want[i], got, want)
		}
	}
}
