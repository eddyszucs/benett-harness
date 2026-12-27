//go:build windows

package tools

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// shortPathName returns the Windows 8.3 short spelling of path.
func shortPathName(path string) (string, error) {
	from, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return "", err
	}
	const maxPath = 1 << 16
	size := uint32(len(path) + 32)
	for size < maxPath {
		buf := make([]uint16, size)
		n, err := windows.GetShortPathName(from, &buf[0], size)
		if err != nil {
			return "", err
		}
		if n == 0 {
			return "", fmt.Errorf("no short path for %s", path)
		}
		if n < size {
			return windows.UTF16ToString(buf[:n]), nil
		}
		size = n + 1
	}
	return "", fmt.Errorf("short path for %s is too long", path)
}

// TestReadRegistryReadThroughJunctionAuthorizesRealEdit checks that a read
// through a directory junction authorizes an edit of the real path. A
// junction is a reparse point that needs no privilege, so this exercises the
// resolver's link resolution on a machine without the symlink privilege,
// where the directory-symlink test is skipped.
func TestReadRegistryReadThroughJunctionAuthorizesRealEdit(t *testing.T) {
	dir := t.TempDir()
	realDir := filepath.Join(dir, "real")
	if err := os.MkdirAll(realDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	link := filepath.Join(dir, "link")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, realDir).CombinedOutput(); err != nil {
		t.Skipf("cannot create a directory junction: %v: %s", err, strings.TrimSpace(string(out)))
	}
	path := filepath.Join(realDir, "a.txt")
	writeFile(t, path, "hello\n")
	reader, _, _, editor, _, _ := guardedTools(t, dir)

	if _, err := reader.Run(context.Background(), map[string]any{
		"path": filepath.Join("link", "a.txt"),
	}); err != nil {
		t.Fatalf("read_file through the junction: %v", err)
	}
	if _, err := editor.Run(context.Background(), map[string]any{
		"path": filepath.Join("real", "a.txt"), "old_string": "hello", "new_string": "bye",
	}); err != nil {
		t.Fatalf("edit_file via the real path after a read through the junction: %v", err)
	}
	if got := readFile(t, path); got != "bye\n" {
		t.Fatalf("a.txt = %q, want bye", got)
	}
}

// TestReadRegistryShortPathReadAuthorizesLongPathEdit checks that a read
// through the 8.3 short alias of a directory authorizes an edit through the
// long spelling of the same file. The edit resolves inside the working
// directory, and the two spellings must produce one canonical key.
func TestReadRegistryShortPathReadAuthorizesLongPathEdit(t *testing.T) {
	base, err := os.MkdirTemp("", "benett-task14-long-name-")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(base) })
	longDir := filepath.Join(base, "long-directory-name-for-short-alias")
	if err := os.Mkdir(longDir, 0o755); err != nil {
		t.Fatalf("Mkdir: %v", err)
	}
	shortDir, err := shortPathName(longDir)
	if err != nil {
		t.Skipf("cannot compute the short path: %v", err)
	}
	if strings.EqualFold(filepath.Clean(shortDir), filepath.Clean(longDir)) {
		t.Skipf("the volume has no 8.3 alias for %s", longDir)
	}
	t.Logf("long=%s short=%s", longDir, shortDir)

	writeFile(t, filepath.Join(longDir, "a.txt"), "hello\n")
	writeFile(t, filepath.Join(longDir, "b.txt"), "hello\n")
	reader, _, _, editor, _, _ := guardedTools(t, longDir)

	// A read through the short alias authorizes an edit through the long path.
	if _, err := reader.Run(context.Background(), map[string]any{
		"path": filepath.Join(shortDir, "a.txt"),
	}); err != nil {
		t.Fatalf("read_file via the 8.3 short path: %v", err)
	}
	if _, err := editor.Run(context.Background(), map[string]any{
		"path": filepath.Join(longDir, "a.txt"), "old_string": "hello", "new_string": "bye",
	}); err != nil {
		t.Fatalf("edit_file via the long path after a short-path read: %v", err)
	}
	if got := readFile(t, filepath.Join(longDir, "a.txt")); got != "bye\n" {
		t.Fatalf("a.txt = %q, want bye", got)
	}

	// A short-path read of a file whose name carries a mixed-case spelling
	// authorizes the long path too (case folding and short expansion together).
	upperShort := strings.ToUpper(filepath.Join(shortDir, "b.txt"))
	if _, err := reader.Run(context.Background(), map[string]any{"path": upperShort}); err != nil {
		t.Fatalf("read_file via the upper-cased short path: %v", err)
	}
	if _, err := editor.Run(context.Background(), map[string]any{
		"path": filepath.Join(longDir, "b.txt"), "old_string": "hello", "new_string": "bye",
	}); err != nil {
		t.Fatalf("edit_file via the long path after an upper-cased short read: %v", err)
	}
	if got := readFile(t, filepath.Join(longDir, "b.txt")); got != "bye\n" {
		t.Fatalf("b.txt = %q, want bye", got)
	}
}
