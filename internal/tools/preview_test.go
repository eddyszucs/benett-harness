package tools

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// multiHunkCase is one shared expectation for the preview and the result
// payload: wantBody is the unified-diff body after the ---/+++ file headers.
type multiHunkCase struct {
	name     string
	oldText  string
	newText  string
	wantBody string
}

// numberedLines builds count lines named "line 01", "line 02", ...
func numberedLines(count int) []string {
	lines := make([]string, count)
	for i := range lines {
		lines[i] = fmt.Sprintf("line %02d", i+1)
	}
	return lines
}

// joinLines returns lines as an LF-terminated text.
func joinLines(lines []string) string {
	return strings.Join(lines, "\n") + "\n"
}

// multiHunkCases are the table-driven cases both renderers must satisfy.
func multiHunkCases() []multiHunkCase {
	scatteredOld := numberedLines(30)
	scatteredNew := numberedLines(30)
	scatteredNew[1] = "line 02 changed"
	scatteredNew[14] = "line 15 changed"
	scatteredNew[28] = "line 29 changed"

	nearbyOld := numberedLines(20)
	nearbyNew := numberedLines(20)
	nearbyNew[4] = "line 05 changed"
	nearbyNew[11] = "line 12 changed"

	return []multiHunkCase{
		{
			name:    "scattered edits produce three hunks",
			oldText: joinLines(scatteredOld),
			newText: joinLines(scatteredNew),
			wantBody: "@@ -1,5 +1,5 @@\n" +
				" line 01\n" +
				"-line 02\n" +
				"+line 02 changed\n" +
				" line 03\n" +
				" line 04\n" +
				" line 05\n" +
				"@@ -12,7 +12,7 @@\n" +
				" line 12\n" +
				" line 13\n" +
				" line 14\n" +
				"-line 15\n" +
				"+line 15 changed\n" +
				" line 16\n" +
				" line 17\n" +
				" line 18\n" +
				"@@ -26,5 +26,5 @@\n" +
				" line 26\n" +
				" line 27\n" +
				" line 28\n" +
				"-line 29\n" +
				"+line 29 changed\n" +
				" line 30\n",
		},
		{
			name:    "edits within twice the context merge into one hunk",
			oldText: joinLines(nearbyOld),
			newText: joinLines(nearbyNew),
			wantBody: "@@ -2,14 +2,14 @@\n" +
				" line 02\n" +
				" line 03\n" +
				" line 04\n" +
				"-line 05\n" +
				"+line 05 changed\n" +
				" line 06\n" +
				" line 07\n" +
				" line 08\n" +
				" line 09\n" +
				" line 10\n" +
				" line 11\n" +
				"-line 12\n" +
				"+line 12 changed\n" +
				" line 13\n" +
				" line 14\n" +
				" line 15\n",
		},
		{
			name:    "pure insertion",
			oldText: "alpha\nbeta\ngamma\ndelta\nepsilon\n",
			newText: "alpha\nbeta\ninserted\ngamma\ndelta\nepsilon\n",
			wantBody: "@@ -1,5 +1,6 @@\n" +
				" alpha\n" +
				" beta\n" +
				"+inserted\n" +
				" gamma\n" +
				" delta\n" +
				" epsilon\n",
		},
		{
			name:    "pure deletion",
			oldText: "alpha\nbeta\ngamma\ndelta\nepsilon\n",
			newText: "alpha\nbeta\ndelta\nepsilon\n",
			wantBody: "@@ -1,5 +1,4 @@\n" +
				" alpha\n" +
				" beta\n" +
				"-gamma\n" +
				" delta\n" +
				" epsilon\n",
		},
		{
			name:     "identical texts have no hunks",
			oldText:  "alpha\nbeta\ngamma\n",
			newText:  "alpha\nbeta\ngamma\n",
			wantBody: "",
		},
		{
			name:    "new file has a zero old count",
			oldText: "",
			newText: "first\nsecond\n",
			wantBody: "@@ -0,0 +1,2 @@\n" +
				"+first\n" +
				"+second\n",
		},
		{
			name:    "emptied file has a zero new count",
			oldText: "first\nsecond\n",
			newText: "",
			wantBody: "@@ -1,2 +0,0 @@\n" +
				"-first\n" +
				"-second\n",
		},
	}
}

// TestMultiHunkPreview checks the approval preview renders real hunks with
// correct unified-diff headers and context.
func TestMultiHunkPreview(t *testing.T) {
	for _, tc := range multiHunkCases() {
		t.Run(tc.name, func(t *testing.T) {
			const path = "sample.go"
			want := "--- " + path + "\n+++ " + path + "\n" + tc.wantBody
			if got := diffPreview(path, tc.oldText, tc.newText); got != want {
				t.Errorf("diffPreview:\n got %q\nwant %q", got, want)
			}
		})
	}
}

// TestDiffHunksFallbackOnLargeInput checks the LCS cell guard falls back to
// the prefix/suffix block without allocating the oversized table.
func TestDiffHunksFallbackOnLargeInput(t *testing.T) {
	oldLines := numberedLines(2001)
	newLines := numberedLines(2001)
	newLines[1000] = "line 1001 changed"

	got := diffPreview("big.go", joinLines(oldLines), joinLines(newLines))
	for _, want := range []string{
		"@@ -998,7 +998,7 @@",
		"-line 1001\n",
		"+line 1001 changed\n",
		" line 998\n",
		" line 1004\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("fallback diff is missing %q:\n%s", want, got)
		}
	}
}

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
