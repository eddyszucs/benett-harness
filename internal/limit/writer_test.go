package limit

import (
	"strings"
	"testing"
)

func TestWriterKeepsThePrefixAndCountsTheDrop(t *testing.T) {
	w := NewWriter(5)
	if _, err := w.Write([]byte("abcdefgh")); err != nil {
		t.Fatal(err)
	}
	if got := w.String(); got != "abcde" {
		t.Errorf("retained = %q, want abcde", got)
	}
	if got := w.Dropped(); got != 3 {
		t.Errorf("dropped = %d, want 3", got)
	}
}

func TestWriterDrainsEveryChunk(t *testing.T) {
	w := NewWriter(3)
	for i := 0; i < 1000; i++ {
		if _, err := w.Write([]byte(strings.Repeat("x", 100))); err != nil {
			t.Fatal(err)
		}
	}
	if w.Len() != 3 {
		t.Errorf("len = %d, want 3", w.Len())
	}
	if w.Dropped() != 100000-3 {
		t.Errorf("dropped = %d, want 99997", w.Dropped())
	}
}
