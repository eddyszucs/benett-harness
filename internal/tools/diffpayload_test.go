package tools

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

// summaryLine returns the first line of a tool result.
func summaryLine(out string) string {
	if index := strings.IndexByte(out, '\n'); index >= 0 {
		return out[:index]
	}
	return out
}

// assertBoundedDiff checks that the diff appended to a summary fits the
// payload budget and is valid UTF-8.
func assertBoundedDiff(t *testing.T, out, summary string) string {
	t.Helper()

	if !strings.HasPrefix(out, summary+"\n\n") {
		t.Fatalf("the result does not carry a diff after the summary:\n got %q\nwant prefix %q", out, summary+"\n\n")
	}
	if !strings.Contains(summary, "\n") && summaryLine(out) != summary {
		t.Fatalf("the summary line changed: got %q, want %q", summaryLine(out), summary)
	}
	diff := strings.TrimPrefix(out, summary+"\n\n")
	appended := strings.TrimPrefix(out, summary)
	if len(appended) > diffPayloadBudget {
		t.Errorf("the appended diff payload (blank line, diff and marker) is %d bytes, want at most %d", len(appended), diffPayloadBudget)
	}
	if len(summary)+len(appended) != len(out) {
		t.Errorf("the summary length changed: got %d, want %d", len(out), len(summary)+len(appended))
	}
	if !utf8.ValidString(out) {
		t.Errorf("the result is not valid UTF-8")
	}
	return diff
}

func TestWriteFileResultCarriesTheDiff(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "main.go")
	writeFixture(t, path, "package main\n\nfunc main() {\n\tprintln(\"old\")\n}\n")

	content := "package main\n\nfunc main() {\n\tprintln(\"new\")\n}\n"
	out, err := NewWriteFile().Run(context.Background(), map[string]any{
		"path":    path,
		"content": content,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	summary := fmt.Sprintf("wrote %s (%d bytes)", path, len(content))
	diff := assertBoundedDiff(t, out, summary)
	for _, want := range []string{"--- " + path, "+++ " + path, "-\tprintln(\"old\")", "+\tprintln(\"new\")", " package main"} {
		if !strings.Contains(diff, want) {
			t.Errorf("the diff does not contain %q:\n%s", want, diff)
		}
	}
}

func TestWriteFileResultShowsANewFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "new.go")

	out, err := NewWriteFile().Run(context.Background(), map[string]any{
		"path":    path,
		"content": "package new\n",
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	summary := fmt.Sprintf("wrote %s (%d bytes)", path, len("package new\n"))
	diff := assertBoundedDiff(t, out, summary)
	if !strings.Contains(diff, "+package new") {
		t.Errorf("the diff does not show the added line:\n%s", diff)
	}
}

func TestWriteFileResultLeavesOutAnUnchangedDiff(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "same.txt")
	writeFixture(t, path, "same\r\n")

	out, err := NewWriteFile().Run(context.Background(), map[string]any{
		"path":    path,
		"content": "same\r\n",
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	want := fmt.Sprintf("wrote %s (%d bytes)", path, len("same\n"))
	if out != want {
		t.Errorf("output = %q, want %q: an unchanged write carries no diff", out, want)
	}
}

func TestEditFileResultCarriesTheDiffWithoutCRLF(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "file.txt")
	writeFixture(t, path, "one\r\ntwo\r\n")

	out, err := NewEditFile().Run(context.Background(), map[string]any{
		"path":       path,
		"old_string": "two",
		"new_string": "three",
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	summary := fmt.Sprintf("edited %s (1 replacement)", path)
	diff := assertBoundedDiff(t, out, summary)
	if strings.Contains(out, "\r") {
		t.Errorf("the result carries a CR byte: %q", out)
	}
	for _, want := range []string{"--- " + path, "-two", "+three"} {
		if !strings.Contains(diff, want) {
			t.Errorf("the diff does not contain %q:\n%s", want, diff)
		}
	}
}

func TestApplyPatchResultCarriesPerFileDiffs(t *testing.T) {
	dir := t.TempDir()
	updated := filepath.Join(dir, "main.go")
	added := filepath.Join(dir, "notes.txt")
	writeFile(t, updated, "one\ntwo\n")

	patch := "*** Begin Patch\n" +
		"*** Update File: " + updated + "\n" +
		"@@\n" +
		"-two\n" +
		"+TWO\n" +
		"*** Add File: " + added + "\n" +
		"+hello\n" +
		"*** End Patch\n"

	out, err := NewApplyPatch().Run(context.Background(), map[string]any{"patch": patch})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	summary := "M " + updated + " (1 hunk)\nA " + added
	diff := assertBoundedDiff(t, out, summary)
	for _, want := range []string{
		"--- " + updated,
		"-two",
		"+TWO",
		"--- " + added,
		"+++ " + added,
		"+hello",
	} {
		if !strings.Contains(diff, want) {
			t.Errorf("the diff does not contain %q:\n%s", want, diff)
		}
	}
}

func TestWriteFileDiffIsCappedWithAMarker(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "big.go")
	content := strings.Repeat("é line\n", 2000)

	out, err := NewWriteFile().Run(context.Background(), map[string]any{
		"path":    path,
		"content": content,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	summary := fmt.Sprintf("wrote %s (%d bytes)", path, len(content))
	diff := assertBoundedDiff(t, out, summary)
	if !strings.Contains(diff, "diff truncated") {
		t.Errorf("the capped diff carries no truncation marker")
	}
}

func TestEditFileDiffIsCappedOnASingleLongLine(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "file.txt")
	writeFixture(t, path, "target\n")

	replacement := strings.Repeat("é", 8000)
	out, err := NewEditFile().Run(context.Background(), map[string]any{
		"path":       path,
		"old_string": "target",
		"new_string": replacement,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	summary := fmt.Sprintf("edited %s (1 replacement)", path)
	diff := assertBoundedDiff(t, out, summary)
	if !strings.Contains(diff, "diff truncated") {
		t.Errorf("the capped diff carries no truncation marker")
	}
}

func TestApplyPatchDiffIsCappedAcrossFiles(t *testing.T) {
	dir := t.TempDir()
	first := filepath.Join(dir, "first.go")
	second := filepath.Join(dir, "second.go")

	var patch strings.Builder
	patch.WriteString("*** Begin Patch\n")
	for _, path := range []string{first, second} {
		patch.WriteString("*** Add File: " + path + "\n")
		for i := 0; i < 300; i++ {
			fmt.Fprintf(&patch, "+line %03d of the file\n", i)
		}
	}
	patch.WriteString("*** End Patch\n")

	out, err := NewApplyPatch().Run(context.Background(), map[string]any{"patch": patch.String()})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	summary := "A " + first + "\nA " + second
	diff := assertBoundedDiff(t, out, summary)
	if !strings.Contains(diff, "diff truncated") {
		t.Errorf("the capped diff carries no truncation marker")
	}
	if !strings.Contains(diff, "--- "+first) {
		t.Errorf("the diff does not carry the first file:\n%s", diff)
	}
}
