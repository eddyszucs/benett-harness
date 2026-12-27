//go:build !windows

package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// TestReadRegistryRefusesANonRegularExistingTarget checks that an existing
// FIFO is refused by the read-before-write guard instead of being renamed
// over by write_file (or read or deleted by the editing tools).
func TestReadRegistryRefusesANonRegularExistingTarget(t *testing.T) {
	dir := t.TempDir()
	fifo := filepath.Join(dir, "pipe")
	if err := unix.Mkfifo(fifo, 0o600); err != nil {
		t.Skipf("cannot create a FIFO on this platform: %v", err)
	}
	_, _, writer, editor, patcher, _ := guardedTools(t, dir)

	if _, err := writer.Run(context.Background(), map[string]any{"path": "pipe", "content": "x"}); err == nil ||
		!strings.Contains(err.Error(), "read this file first") ||
		!strings.Contains(err.Error(), "existing target is not a regular file") {
		t.Fatalf("write_file to an existing FIFO = %v, want the non-regular refusal", err)
	}
	if err := editor.CheckReadBeforeWrite(map[string]any{
		"path": "pipe", "old_string": "x", "new_string": "y",
	}); err == nil || !strings.Contains(err.Error(), "existing target is not a regular file") {
		t.Fatalf("edit_file CheckReadBeforeWrite on a FIFO = %v, want the non-regular refusal", err)
	}
	patch := "*** Begin Patch\n*** Delete File: " + fifo + "\n*** End Patch\n"
	if err := patcher.CheckReadBeforeWrite(map[string]any{"patch": patch}); err == nil ||
		!strings.Contains(err.Error(), "existing target is not a regular file") {
		t.Fatalf("apply_patch CheckReadBeforeWrite on a FIFO = %v, want the non-regular refusal", err)
	}
	info, err := os.Lstat(fifo)
	if err != nil {
		t.Fatalf("stat the FIFO: %v", err)
	}
	if info.Mode()&os.ModeNamedPipe == 0 {
		t.Fatalf("the FIFO was replaced: mode = %v", info.Mode())
	}
}
