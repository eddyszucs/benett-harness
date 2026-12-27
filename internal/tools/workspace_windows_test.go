//go:build windows

package tools

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/workspace"
)

// createDirectoryLink creates a Windows directory junction, which needs no
// symbolic-link privilege. A relative target is resolved from the directory
// that holds the link.
func createDirectoryLink(link, target string) error {
	cmd := exec.Command("cmd", "/c", "mklink", "/J", link, target)
	if !filepath.IsAbs(target) {
		cmd.Dir = filepath.Dir(link)
	}
	return cmd.Run()
}

func TestWriteFileRefusesAWriteThroughAJunction(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	link := filepath.Join(root, "outside")
	if err := exec.Command("cmd", "/c", "mklink", "/J", link, outside).Run(); err != nil {
		t.Skipf("cannot create a junction: %v", err)
	}
	resolver, err := workspace.New(root, nil)
	if err != nil {
		t.Fatal(err)
	}

	_, err = NewWriteFile(WithResolver(resolver)).Run(context.Background(), map[string]any{
		"path":    filepath.Join("outside", "file.txt"),
		"content": "should not be written",
	})
	if err == nil {
		t.Fatal("write_file followed a junction outside the workdir")
	}
	if _, statErr := os.Stat(filepath.Join(outside, "file.txt")); !os.IsNotExist(statErr) {
		t.Fatalf("the target outside the workdir was created: %v", statErr)
	}
}
