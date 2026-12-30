package tools

import (
	"fmt"
	"strings"
	"testing"
)

// TestMapOrderedPreservesOrder checks the shared pool: results come
// back in item order regardless of completion order, including
// from more workers than items.
func TestMapOrderedPreservesOrder(t *testing.T) {
	items := make([]string, 50)
	for i := range items {
		items[i] = fmt.Sprintf("item-%d", i)
	}
	got := mapOrdered(items, 16, func(item string) string {
		return strings.ToUpper(item)
	})
	if len(got) != len(items) {
		t.Fatalf("got %d results, want %d", len(got), len(items))
	}
	for i, want := range items {
		if got[i] != strings.ToUpper(want) {
			t.Errorf("result %d = %q, want %q", i, got[i], strings.ToUpper(want))
		}
	}
	if got := mapOrdered(nil, 8, func(item string) string { return item }); len(got) != 0 {
		t.Errorf("empty input gave %v, want no results", got)
	}
}
