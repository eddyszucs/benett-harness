package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEditFilePreservesCRLF(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "crlf.txt")
	if err := os.WriteFile(path, []byte("first\r\nsecond\r\nthird\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := NewEditFile().Run(context.Background(), map[string]any{
		"path": path, "old_string": "second", "new_string": "SECOND",
	}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := "first\r\nSECOND\r\nthird\r\n"
	if string(got) != want {
		t.Fatalf("the file = %q, want %q", got, want)
	}
}

func TestApplyPatchPreservesCRLF(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "crlf.txt")
	if err := os.WriteFile(path, []byte("first\r\nsecond\r\nthird\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	patch := "*** Begin Patch\n*** Update File: " + path + "\n@@\n-second\n+SECOND\n*** End Patch\n"
	if _, err := NewApplyPatch().Run(context.Background(), map[string]any{"patch": patch}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := "first\r\nSECOND\r\nthird\r\n"
	if string(got) != want {
		t.Fatalf("the file = %q, want %q", got, want)
	}
}

func TestApplyPatchChangesNothingWhenALaterHunkFails(t *testing.T) {
	dir := t.TempDir()
	first := filepath.Join(dir, "first.txt")
	second := filepath.Join(dir, "second.txt")
	if err := os.WriteFile(first, []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(second, []byte("two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	patch := "*** Begin Patch\n" +
		"*** Update File: " + first + "\n@@\n-one\n+ONE\n" +
		"*** Update File: " + second + "\n@@\n-not-there\n+X\n" +
		"*** End Patch\n"
	_, err := NewApplyPatch().Run(context.Background(), map[string]any{"patch": patch})
	if err == nil {
		t.Fatal("the patch succeeded although a hunk did not apply")
	}
	data, readErr := os.ReadFile(first)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if string(data) != "one\n" {
		t.Fatalf("the first file changed to %q", data)
	}
}

func TestApplyPatchAddRefusesAnExistingFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "exists.txt")
	if err := os.WriteFile(path, []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	patch := "*** Begin Patch\n*** Add File: " + path + "\n+new\n*** End Patch\n"
	_, err := NewApplyPatch().Run(context.Background(), map[string]any{"patch": patch})
	if err == nil {
		t.Fatal("add overwrote an existing file")
	}
	data, _ := os.ReadFile(path)
	if string(data) != "old\n" {
		t.Fatalf("the existing file changed to %q", data)
	}
}

func TestEditPreviewHonoursReplaceAll(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "file.txt")
	if err := os.WriteFile(path, []byte("alpha\nbeta\nalpha\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	preview, err := NewEditFile().Preview(map[string]any{
		"path": path, "old_string": "alpha", "new_string": "delta", "replace_all": true,
	})
	if err != nil {
		t.Fatalf("Preview: %v", err)
	}
	if strings.Count(preview, "+delta") != 2 {
		t.Fatalf("the preview does not show both replacements:\n%s", preview)
	}
}
