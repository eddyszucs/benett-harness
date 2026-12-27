//go:build !windows

package tools

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/workspace"
)

// createDirectoryLink creates a directory symbolic link.
func createDirectoryLink(link, target string) error {
	return os.Symlink(target, link)
}

func TestWriteFileRefusesASymlinkTarget(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	target := filepath.Join(outside, "file.txt")
	if err := os.WriteFile(target, []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link.txt")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("cannot create a symlink: %v", err)
	}
	resolver, err := workspace.New(root, nil)
	if err != nil {
		t.Fatal(err)
	}

	_, err = NewWriteFile(WithResolver(resolver)).Run(context.Background(), map[string]any{
		"path":    "link.txt",
		"content": "changed",
	})
	if err == nil {
		t.Fatal("write_file followed a final symlink")
	}
	data, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "original" {
		t.Fatalf("the symlink target changed to %q", data)
	}
}
