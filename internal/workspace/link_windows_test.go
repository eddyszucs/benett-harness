//go:build windows

package workspace

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// TestResolveForWriteRejectsJunctions checks the Windows path alias that does
// not require the symlink privilege: a directory junction.
func TestResolveForWriteRejectsJunctions(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	inside := filepath.Join(root, "inside")
	if err := os.Mkdir(inside, 0o755); err != nil {
		t.Fatal(err)
	}

	outsideLink := filepath.Join(root, "outside-link")
	if err := junction(outsideLink, outside); err != nil {
		t.Skipf("cannot create a junction: %v", err)
	}
	insideLink := filepath.Join(root, "inside-link")
	if err := junction(insideLink, inside); err != nil {
		t.Skipf("cannot create a junction: %v", err)
	}

	r, err := New(root, nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	if _, err := r.ResolveForWrite(filepath.Join("outside-link", "file.txt")); err == nil {
		t.Fatal("ResolveForWrite accepted a write through an outside junction")
	}
	if _, err := r.ResolveForWrite("inside-link"); err == nil {
		t.Fatal("ResolveForWrite accepted a junction as the final path")
	}
	if _, err := r.ResolveForWrite(filepath.Join("inside-link", "file.txt")); err != nil {
		t.Fatalf("ResolveForWrite through a junction that resolves inside: %v", err)
	}
}

// junction creates a Windows directory junction without requiring the
// symbolic-link privilege.
func junction(link, target string) error {
	cmd := exec.Command("cmd", "/c", "mklink", "/J", link, target)
	return cmd.Run()
}
