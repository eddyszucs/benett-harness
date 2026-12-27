package workspace

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestResolveForWriteKeepsAliasOfDuplicateCanonicalRoot checks that an extra
// directory whose canonical form duplicates the working root still keeps its
// own lexical spelling, so a protected path written through that alias is
// refused.
func TestResolveForWriteKeepsAliasOfDuplicateCanonicalRoot(t *testing.T) {
	realRoot := t.TempDir()
	proj := filepath.Join(realRoot, "proj")
	content := filepath.Join(proj, "content")
	if err := os.MkdirAll(content, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(content, "config"), []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := createDirectoryLink(filepath.Join(proj, ".git"), content); err != nil {
		t.Skipf("cannot create a directory link: %v", err)
	}
	aliasProj := filepath.Join(t.TempDir(), "aliasproj")
	if err := createDirectoryLink(aliasProj, proj); err != nil {
		t.Skipf("cannot create a directory link: %v", err)
	}

	r, err := New(proj, []string{aliasProj})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if got := len(r.Roots()); got != 1 {
		t.Errorf("Roots() has %d entries, want the one canonical root: %v", got, r.Roots())
	}
	wantLexical := []string{filepath.Clean(proj), filepath.Clean(aliasProj)}
	lexical := r.LexicalRoots()
	if len(lexical) != len(wantLexical) {
		t.Errorf("LexicalRoots() = %v, want %v", lexical, wantLexical)
	} else {
		for i, want := range wantLexical {
			if lexical[i] != want {
				t.Errorf("LexicalRoots()[%d] = %q, want %q", i, lexical[i], want)
			}
		}
	}

	target := filepath.Join(aliasProj, ".git", "config")
	if _, err := r.ResolveForWrite(target); err == nil {
		t.Fatalf("ResolveForWrite(%q) accepted a protected path through an alias root", target)
	} else if !strings.Contains(err.Error(), "protected") {
		t.Errorf("ResolveForWrite(%q) error = %q, want it to name the path as protected", target, err)
	}

	data, err := os.ReadFile(filepath.Join(content, "config"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "original" {
		t.Errorf("content/config changed to %q", data)
	}
}

// TestResolveForWriteRefusesProtectedUnderSymlinkedRoot checks that a write
// target below a workspace root that was reached through a symlink or
// junction, and through a ".git" alias that resolves to a directory without
// that component, is still refused.
func TestResolveForWriteRefusesProtectedUnderSymlinkedRoot(t *testing.T) {
	realRoot := t.TempDir()
	content := filepath.Join(realRoot, "content")
	if err := os.MkdirAll(content, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(content, "config"), []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := createDirectoryLink(filepath.Join(realRoot, ".git"), content); err != nil {
		t.Skipf("cannot create a directory link: %v", err)
	}
	linkRoot := filepath.Join(t.TempDir(), "project")
	if err := createDirectoryLink(linkRoot, realRoot); err != nil {
		t.Skipf("cannot create a directory link: %v", err)
	}

	r, err := New(linkRoot, nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	lexical := r.LexicalRoots()
	if len(lexical) != 1 || lexical[0] != filepath.Clean(linkRoot) {
		t.Errorf("LexicalRoots() = %v, want %q", lexical, filepath.Clean(linkRoot))
	}

	for _, target := range []string{
		filepath.Join(linkRoot, ".git", "config"),
		filepath.Join(".git", "config"),
	} {
		if _, err := r.ResolveForWrite(target); err == nil {
			t.Errorf("ResolveForWrite(%q) accepted a protected path under a symlinked root", target)
		} else if !strings.Contains(err.Error(), "protected") {
			t.Errorf("ResolveForWrite(%q) error = %q, want it to name the path as protected", target, err)
		}
	}

	data, err := os.ReadFile(filepath.Join(content, "config"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "original" {
		t.Errorf("content/config changed to %q", data)
	}
}
