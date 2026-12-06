package workspace

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolveRelativeAndAbsolutePaths(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}

	r, err := New(root, nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	tests := []struct {
		path string
		want string
	}{
		{path: "file.txt", want: filepath.Join(root, "file.txt")},
		{path: filepath.Join("sub", "file.txt"), want: filepath.Join(root, "sub", "file.txt")},
		{path: filepath.Join(root, "file.txt"), want: filepath.Join(root, "file.txt")},
		{path: filepath.Join(root, "sub", "..", "file.txt"), want: filepath.Join(root, "file.txt")},
	}
	for _, tt := range tests {
		got, err := r.Resolve(tt.path)
		if err != nil {
			t.Fatalf("Resolve(%q): %v", tt.path, err)
		}
		if got != tt.want {
			t.Errorf("Resolve(%q) = %q, want %q", tt.path, got, tt.want)
		}
	}
}

func TestResolveForWriteAllowsNewFilesAndRejectsEscapes(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	r, err := New(root, nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	got, err := r.ResolveForWrite(filepath.Join("new", "dir", "file.txt"))
	if err != nil {
		t.Fatalf("ResolveForWrite inside: %v", err)
	}
	if want := filepath.Join(root, "new", "dir", "file.txt"); got != want {
		t.Errorf("ResolveForWrite = %q, want %q", got, want)
	}

	if _, err := r.ResolveForWrite(filepath.Join("..", filepath.Base(outside), "file.txt")); err == nil {
		t.Fatal("ResolveForWrite accepted a path outside the root")
	}

	if _, err := r.ResolveForWrite(filepath.Join(outside, "file.txt")); err == nil {
		t.Fatal("ResolveForWrite accepted an absolute path outside the root")
	}
}

func TestExtraRootsAreAllowed(t *testing.T) {
	root := t.TempDir()
	extra := t.TempDir()
	r, err := New(root, []string{extra})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	got, err := r.ResolveForWrite(filepath.Join(extra, "file.txt"))
	if err != nil {
		t.Fatalf("ResolveForWrite extra: %v", err)
	}
	if want := filepath.Join(extra, "file.txt"); got != want {
		t.Errorf("ResolveForWrite = %q, want %q", got, want)
	}
	if !r.Contains(filepath.Join(extra, "file.txt")) {
		t.Error("Contains(extra file) = false")
	}
}

func TestResolveUsesTheCanonicalRoot(t *testing.T) {
	realRoot := t.TempDir()
	link := filepath.Join(t.TempDir(), "linked-root")
	if err := os.Symlink(realRoot, link); err != nil {
		t.Skipf("cannot create a root symlink: %v", err)
	}

	r, err := New(link, nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if r.Root() != filepath.Clean(realRoot) {
		t.Errorf("Root() = %q, want %q", r.Root(), filepath.Clean(realRoot))
	}
}

func TestWithinDoesNotMatchPrefixSiblings(t *testing.T) {
	root := filepath.Join(t.TempDir(), "work")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	sibling := root + "-sibling"
	if Within(root, sibling) {
		t.Errorf("Within(%q, %q) = true", root, sibling)
	}
	if !Within(root, filepath.Join(root, "file")) {
		t.Error("Within(root, root/file) = false")
	}
}
