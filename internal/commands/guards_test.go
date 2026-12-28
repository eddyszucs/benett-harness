package commands

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/discovery"
)

// TestLoadRefusesASymlinkedCommandFile checks the symlink guard the commands
// loader shares with the factory library: a command that is a link to a file
// outside the root fails the load, because a command that looks loaded but
// is not is a trap.
func TestLoadRefusesASymlinkedCommandFile(t *testing.T) {
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "escaped.md")
	if err := os.WriteFile(outside, []byte("---\ndescription: Outside\n---\n\nBody.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "escaped.md")); err != nil {
		t.Skipf("cannot create a symbolic link: %v", err)
	}

	_, err := Load("", dir)
	if err == nil {
		t.Fatal("Load read a command behind a symlink")
	}
	if !strings.Contains(err.Error(), "escaped.md") {
		t.Errorf("error = %q, want it to name the refused command", err)
	}
}

// TestLoadRefusesACommandFileOverTheCap checks that the commands loader
// applies the size cap of the factory library to a command file.
func TestLoadRefusesACommandFileOverTheCap(t *testing.T) {
	dir := t.TempDir()
	content := "---\ndescription: Too big\n---\n\n" +
		strings.Repeat("x", int(discovery.DefaultMaxFileBytes)+1)
	if err := os.WriteFile(filepath.Join(dir, "huge.md"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	_, err := Load("", dir)
	if err == nil {
		t.Fatal("Load read an oversized command")
	}
	if !strings.Contains(err.Error(), "larger than") {
		t.Errorf("error = %q, want it to report the size cap", err)
	}
}
