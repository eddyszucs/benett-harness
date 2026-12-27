//go:build windows

package workspace

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestCanonicalKeyFoldsShortNamesAndCase checks that Resolver.CanonicalKey
// gives one key for the long spelling, the 8.3 short alias and a different
// case of the same file.
func TestCanonicalKeyFoldsShortNamesAndCase(t *testing.T) {
	base := t.TempDir()
	longDir := filepath.Join(base, "long-directory-name-for-short-alias")
	if err := os.Mkdir(longDir, 0o755); err != nil {
		t.Fatal(err)
	}
	longFile := filepath.Join(longDir, "file.txt")
	if err := os.WriteFile(longFile, []byte("content"), 0o644); err != nil {
		t.Fatal(err)
	}
	shortDir, err := shortPathName(longDir)
	if err != nil {
		t.Skipf("cannot compute the short path: %v", err)
	}
	if strings.EqualFold(filepath.Clean(shortDir), filepath.Clean(longDir)) {
		t.Skipf("the volume has no 8.3 alias for %s", longDir)
	}

	resolver, err := New(base, nil)
	if err != nil {
		t.Fatalf("workspace.New: %v", err)
	}
	longKey := resolver.CanonicalKey(longFile)
	if longKey == "" {
		t.Fatal("CanonicalKey(longFile) is empty")
	}
	shortFile := filepath.Join(shortDir, "file.txt")
	if got := resolver.CanonicalKey(shortFile); got != longKey {
		t.Errorf("CanonicalKey(%q) = %q, want the long key %q", shortFile, got, longKey)
	}
	upperFile := strings.ToUpper(longFile)
	if got := resolver.CanonicalKey(upperFile); got != longKey {
		t.Errorf("CanonicalKey(%q) = %q, want the long key %q", upperFile, got, longKey)
	}
	if got := resolver.CanonicalKey(""); got != "" {
		t.Errorf("CanonicalKey(\"\") = %q, want empty", got)
	}
}
