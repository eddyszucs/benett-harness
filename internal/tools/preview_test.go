package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestWriteFilePreviewShowsTheNewFile checks that the preview of a write
// shows what the file would contain.
func TestWriteFilePreviewShowsTheNewFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "new.go")

	preview, err := NewWriteFile().Preview(map[string]any{
		"path":    path,
		"content": "package main\n\nfunc main() {}\n",
	})
	if err != nil {
		t.Fatalf("Preview: %v", err)
	}

	if !strings.Contains(preview, "+++ "+path) {
		t.Errorf("preview %q does not name the file", preview)
	}
	if !strings.Contains(preview, "+package main") {
		t.Errorf("preview %q does not show the content that would be written", preview)
	}
}

// TestWriteFilePreviewShowsTheChange checks that the preview of a write on
// an existing file shows the difference and not the whole file.
func TestWriteFilePreviewShowsTheChange(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "main.go")
	writeFixture(t, path, "package main\n\nfunc main() {\n\tprintln(\"old\")\n}\n")

	preview, err := NewWriteFile().Preview(map[string]any{
		"path":    path,
		"content": "package main\n\nfunc main() {\n\tprintln(\"new\")\n}\n",
	})
	if err != nil {
		t.Fatalf("Preview: %v", err)
	}

	if !strings.Contains(preview, "-") || !strings.Contains(preview, "+") {
		t.Fatalf("preview %q does not show a change", preview)
	}
	if !strings.Contains(preview, "old") {
		t.Errorf("preview %q does not show what is replaced", preview)
	}
	if !strings.Contains(preview, "new") {
		t.Errorf("preview %q does not show what is written", preview)
	}
	// The unchanged lines are context, not part of the change.
	if strings.Contains(preview, "-package main") {
		t.Errorf("preview %q reports an unchanged line as removed", preview)
	}
}

// TestEditFilePreviewShowsTheReplacement checks the preview of an exact
// replacement.
func TestEditFilePreviewShowsTheReplacement(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "main.go")
	writeFixture(t, path, "package main\n\nfunc main() {\n\tprintln(\"old\")\n}\n")

	preview, err := NewEditFile().Preview(map[string]any{
		"path":       path,
		"old_string": "println(\"old\")",
		"new_string": "println(\"new\")",
	})
	if err != nil {
		t.Fatalf("Preview: %v", err)
	}

	if !strings.Contains(preview, "-") || !strings.Contains(preview, "+") {
		t.Fatalf("preview %q does not show a change", preview)
	}
	if !strings.Contains(preview, "old") || !strings.Contains(preview, "new") {
		t.Errorf("preview %q does not show the replacement", preview)
	}
}

// TestApplyPatchPreviewShowsTheHunks checks the preview of a patch.
func TestApplyPatchPreviewShowsTheHunks(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "main.go")
	writeFixture(t, path, "package main\n\nfunc main() {\n\tprintln(\"old\")\n}\n")

	preview, err := NewApplyPatch().Preview(map[string]any{
		"patch": "*** Begin Patch\n*** Update File: " + path + "\n@@ func main\n-\tprintln(\"old\")\n+\tprintln(\"new\")\n*** End Patch",
	})
	if err != nil {
		t.Fatalf("Preview: %v", err)
	}

	if !strings.Contains(preview, "--- "+path) {
		t.Errorf("preview %q does not name the file", preview)
	}
	if !strings.Contains(preview, "@@ func main") {
		t.Errorf("preview %q does not name the hunk", preview)
	}
	if !strings.Contains(preview, "-") || !strings.Contains(preview, "+") {
		t.Errorf("preview %q does not show the change", preview)
	}
}

// TestPreviewDoesNotChangeAnything checks that a preview is a preview: the
// file on disk is untouched.
func TestPreviewDoesNotChangeAnything(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "main.go")
	writeFixture(t, path, "package main\n")

	if _, err := NewWriteFile().Preview(map[string]any{
		"path":    path,
		"content": "something else\n",
	}); err != nil {
		t.Fatalf("Preview: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read the file: %v", err)
	}
	if string(data) != "package main\n" {
		t.Errorf("the preview changed the file: %q", data)
	}
}

// TestPreviewOfAToolWithoutOneFails checks that a tool that cannot be
// previewed says so instead of pretending.
func TestPreviewOfAToolWithoutOneFails(t *testing.T) {
	if _, ok := interface{}(NewReadFile()).(Previewer); ok {
		t.Error("read_file has a preview, but it changes nothing")
	}
}

// TestPreviewIsCapped checks that a huge file does not produce a huge
// preview.
func TestPreviewIsCapped(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "big.go")

	var content strings.Builder
	for i := 0; i < 500; i++ {
		content.WriteString("line\n")
	}

	preview, err := NewWriteFile().Preview(map[string]any{
		"path":    path,
		"content": content.String(),
	})
	if err != nil {
		t.Fatalf("Preview: %v", err)
	}
	if !strings.Contains(preview, "preview truncated") {
		t.Errorf("preview %q is not capped", preview[:min(len(preview), 200)])
	}
}
