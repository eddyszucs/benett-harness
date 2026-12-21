package app

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestListFilesWalksWhenNotARepository checks the bounded fallback walk: the
// files are relative slash paths, sorted, and the noisy directories are
// skipped.
func TestListFilesWalksWhenNotARepository(t *testing.T) {
	dir := t.TempDir()
	files := []string{
		"src/main.go",
		"README.md",
		"vendor/dep.go",
		"node_modules/pkg/index.js",
		".git/config",
	}
	for _, rel := range files {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	got := listFiles(dir)
	want := []string{"README.md", "src/main.go"}
	if len(got) != len(want) {
		t.Fatalf("listFiles = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("file %d = %q, want %q", i, got[i], want[i])
		}
	}
}

// TestListFilesUsesGitInARepository checks that a repository uses git and
// honors its ignore rules.
func TestListFilesUsesGitInARepository(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not available")
	}

	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
		}
	}
	run("init", "-q")
	run("config", "user.email", "test@example.invalid")
	run("config", "user.name", "Test")

	for _, rel := range []string{"tracked.go", "ignored.log", "new.go"} {
		if err := os.WriteFile(filepath.Join(dir, rel), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("*.log\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "tracked.go", ".gitignore")

	got := listFiles(dir)
	want := []string{".gitignore", "new.go", "tracked.go"}
	if len(got) != len(want) {
		t.Fatalf("listFiles = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("file %d = %q, want %q", i, got[i], want[i])
		}
	}
}
