//go:build !windows

package workspace

import (
	"os"
	"path/filepath"
	"testing"
)

// TestCanonicalKeyCleansPaths checks that the comparison key folds the
// spellings a Unix path accepts: relative dots, inner dots, duplicate
// separators and a trailing separator.
func TestCanonicalKeyCleansPaths(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	file := filepath.Join(sub, "a.txt")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	resolver, err := New(dir, nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	want := resolver.CanonicalKey(file)
	if want == "" {
		t.Fatal("CanonicalKey(file) is empty")
	}
	spellings := []string{
		"./sub/a.txt",
		"sub/./a.txt",
		"sub//a.txt",
		"sub/a.txt/",
		file,
	}
	for _, spelling := range spellings {
		resolved, err := resolver.Resolve(spelling)
		if err != nil {
			// A trailing separator is not a file path Resolve accepts; the
			// key still cleans it.
			resolved = filepath.Join(dir, spelling)
		}
		if got := resolver.CanonicalKey(resolved); got != want {
			t.Errorf("CanonicalKey(%q) = %q, want %q", spelling, got, want)
		}
	}

	// The key itself cleans an unclean absolute spelling.
	unclean := filepath.Join(dir) + "//sub/./a.txt"
	if got, wantClean := resolver.CanonicalKey(unclean), resolver.CanonicalKey(file); got != wantClean {
		t.Errorf("CanonicalKey(%q) = %q, want %q", unclean, got, wantClean)
	}

	// A trailing space is part of a Unix filename: it must not fold two
	// different files into one key.
	spaced := file + " "
	if resolver.CanonicalKey(spaced) == want {
		t.Errorf("CanonicalKey(%q) folded into the key of %q", spaced, file)
	}
	if got := resolver.CanonicalKey(spaced); got != filepath.Clean(spaced) {
		t.Errorf("CanonicalKey(%q) = %q, want the cleaned spelling unchanged", spaced, got)
	}
}
