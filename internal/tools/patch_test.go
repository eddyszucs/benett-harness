package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestApplyPatchUpdatesAFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "main.go")
	writeFile(t, path, "package main\n\nfunc main() {\n\tprintln(\"old\")\n}\n")

	patch := "*** Begin Patch\n" +
		"*** Update File: " + path + "\n" +
		"@@ func main\n" +
		" func main() {\n" +
		"-\tprintln(\"old\")\n" +
		"+\tprintln(\"new\")\n" +
		" }\n" +
		"*** End Patch\n"

	out, err := NewApplyPatch().Run(context.Background(), map[string]any{"patch": patch})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !strings.Contains(out, "M "+path) {
		t.Errorf("output = %q, want it to report the modified file", out)
	}

	got := readFile(t, path)
	if !strings.Contains(got, "println(\"new\")") {
		t.Errorf("file = %q, want the new line", got)
	}
	if strings.Contains(got, "println(\"old\")") {
		t.Errorf("file = %q, want the old line gone", got)
	}
}

func TestApplyPatchAppliesSeveralHunksInOrder(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "main.go")
	writeFile(t, path, "one\ntwo\nthree\nfour\nfive\n")

	patch := "*** Begin Patch\n" +
		"*** Update File: " + path + "\n" +
		"@@\n" +
		"-one\n" +
		"+ONE\n" +
		"@@\n" +
		"-five\n" +
		"+FIVE\n" +
		"*** End Patch\n"

	if _, err := NewApplyPatch().Run(context.Background(), map[string]any{"patch": patch}); err != nil {
		t.Fatalf("Run: %v", err)
	}

	got := readFile(t, path)
	if got != "ONE\ntwo\nthree\nfour\nFIVE\n" {
		t.Errorf("file = %q, want both hunks applied", got)
	}
}

func TestApplyPatchReportsAFailedHunk(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "main.go")
	writeFile(t, path, "one\ntwo\n")

	patch := "*** Begin Patch\n" +
		"*** Update File: " + path + "\n" +
		"@@\n" +
		"-not in the file\n" +
		"+replacement\n" +
		"*** End Patch\n"

	_, err := NewApplyPatch().Run(context.Background(), map[string]any{"patch": patch})
	if err == nil {
		t.Fatal("Run returned no error: a hunk that does not apply must be reported")
	}
	if !strings.Contains(err.Error(), "did not apply") {
		t.Errorf("error = %q, want it to say the hunk did not apply", err)
	}
	// The error names the hunk and shows what it was looking for, so the
	// model can fix the patch instead of guessing.
	if !strings.Contains(err.Error(), "hunk 1") {
		t.Errorf("error = %q, want it to name the hunk", err)
	}
	if !strings.Contains(err.Error(), "not in the file") {
		t.Errorf("error = %q, want it to show the context the hunk expected", err)
	}
}

func TestApplyPatchAddsAndDeletesFiles(t *testing.T) {
	dir := t.TempDir()
	added := filepath.Join(dir, "added.txt")
	deleted := filepath.Join(dir, "deleted.txt")
	writeFile(t, deleted, "bye\n")

	patch := "*** Begin Patch\n" +
		"*** Add File: " + added + "\n" +
		"+hello\n" +
		"+world\n" +
		"*** Delete File: " + deleted + "\n" +
		"*** End Patch\n"

	if _, err := NewApplyPatch().Run(context.Background(), map[string]any{"patch": patch}); err != nil {
		t.Fatalf("Run: %v", err)
	}

	if got := readFile(t, added); got != "hello\nworld\n" {
		t.Errorf("added file = %q, want %q", got, "hello\nworld\n")
	}
	if _, err := os.Stat(deleted); !os.IsNotExist(err) {
		t.Error("the deleted file still exists")
	}
}

func TestApplyPatchRejectsAMalformedPatch(t *testing.T) {
	tests := []struct {
		name  string
		patch string
	}{
		{name: "no begin marker", patch: "*** Update File: a.go\n"},
		{name: "no end marker", patch: "*** Begin Patch\n*** Update File: a.go\n"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := NewApplyPatch().Run(context.Background(), map[string]any{"patch": tt.patch}); err == nil {
				t.Error("Run returned no error for a malformed patch")
			}
		})
	}
}

// writeFile writes a file, failing the test when it cannot.
func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// readFile reads a file, failing the test when it cannot.
func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
