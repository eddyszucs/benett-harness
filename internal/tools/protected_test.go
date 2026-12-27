package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/workspace"
)

// newProtectedFixture returns a working directory with a resolver and a
// protected path fixture that has existing bytes.
func newProtectedFixture(t *testing.T) (string, *workspace.Resolver) {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".git", "hooks"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".git", "config"), []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".git", "hooks", "pre-commit"), []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}
	resolver, err := workspace.New(root, nil)
	if err != nil {
		t.Fatalf("workspace.New: %v", err)
	}
	return root, resolver
}

// readFixture reads a fixture file after a refused call.
func readFixture(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(data)
}

// TestWriteToolsRefuseProtectedDirectories checks that no write tool touches
// .git, .hg or .svn when the workspace resolver is installed.
func TestWriteToolsRefuseProtectedDirectories(t *testing.T) {
	protectedPaths := []string{
		filepath.Join(".git", "config"),
		filepath.Join(".git", "hooks", "pre-commit"),
		filepath.Join(".hg", "x"),
		filepath.Join(".svn", "x"),
		filepath.Join(".GIT", "config"),
	}

	for _, rel := range protectedPaths {
		t.Run("write_file/"+rel, func(t *testing.T) {
			root, resolver := newProtectedFixture(t)
			tool := NewWriteFile(WithResolver(resolver))
			_, err := tool.Run(context.Background(), map[string]any{"path": rel, "content": "changed"})
			if err == nil {
				t.Fatalf("write_file wrote %s", rel)
			}
			if !strings.Contains(err.Error(), "protected") {
				t.Errorf("error = %q, want it to name the path as protected", err)
			}
			// An existing fixture must keep its bytes, and a name that did
			// not exist must still not exist. A case-variant of an existing
			// fixture is the same file on a case-insensitive filesystem.
			target := filepath.Join(root, rel)
			if data, readErr := os.ReadFile(target); readErr == nil {
				if string(data) != "original" {
					t.Errorf("%s changed to %q", rel, data)
				}
			} else if !os.IsNotExist(readErr) {
				t.Errorf("stat %s: %v", rel, readErr)
			}
		})
	}

	t.Run("edit_file", func(t *testing.T) {
		root, resolver := newProtectedFixture(t)
		tool := NewEditFile(WithResolver(resolver))
		_, err := tool.Run(context.Background(), map[string]any{
			"path":       filepath.Join(".git", "config"),
			"old_string": "original",
			"new_string": "changed",
		})
		if err == nil {
			t.Fatal("edit_file edited .git/config")
		}
		if !strings.Contains(err.Error(), "protected") {
			t.Errorf("error = %q, want it to name the path as protected", err)
		}
		if got := readFixture(t, filepath.Join(root, ".git", "config")); got != "original" {
			t.Errorf(".git/config changed to %q", got)
		}
	})

	t.Run("write_file allows a sibling", func(t *testing.T) {
		root, resolver := newProtectedFixture(t)
		tool := NewWriteFile(WithResolver(resolver))
		if _, err := tool.Run(context.Background(), map[string]any{"path": ".gitignore", "content": "*.log\n"}); err != nil {
			t.Fatalf("write_file .gitignore: %v", err)
		}
		if got := readFixture(t, filepath.Join(root, ".gitignore")); got != "*.log\n" {
			t.Errorf(".gitignore = %q", got)
		}
	})
}

// TestApplyPatchRefusesProtectedPathsWithoutWritingAnything checks that a
// mixed patch is refused as a whole: the ordinary file of the same patch is
// not written when another operation targets .git.
func TestApplyPatchRefusesProtectedPathsWithoutWritingAnything(t *testing.T) {
	root, resolver := newProtectedFixture(t)
	readme := filepath.Join(root, "README.md")
	if err := os.WriteFile(readme, []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tool := NewApplyPatch(WithResolver(resolver))
	patch := "*** Begin Patch\n" +
		"*** Update File: README.md\n" +
		"@@\n" +
		"-hello\n" +
		"+changed\n" +
		"*** Update File: .git/config\n" +
		"@@\n" +
		"-original\n" +
		"+changed\n" +
		"*** End Patch\n"

	_, err := tool.Run(context.Background(), map[string]any{"patch": patch})
	if err == nil {
		t.Fatal("apply_patch applied a patch that writes .git/config")
	}
	if !strings.Contains(err.Error(), "protected") {
		t.Errorf("error = %q, want it to name the path as protected", err)
	}
	if got := readFixture(t, readme); got != "hello\n" {
		t.Errorf("README.md changed to %q, want the patch refused as a whole", got)
	}
	if got := readFixture(t, filepath.Join(root, ".git", "config")); got != "original" {
		t.Errorf(".git/config changed to %q", got)
	}

	// A patch that adds a file under a protected directory is refused and
	// leaves no file behind.
	patch = "*** Begin Patch\n*** Add File: .hg/x\n+new\n*** End Patch\n"
	if _, err := tool.Run(context.Background(), map[string]any{"patch": patch}); err == nil {
		t.Fatal("apply_patch added a file under .hg")
	}
	if _, statErr := os.Stat(filepath.Join(root, ".hg", "x")); !os.IsNotExist(statErr) {
		t.Errorf(".hg/x exists after the refused patch: %v", statErr)
	}
}
