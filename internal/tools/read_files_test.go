package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// readFilesFixture writes a file for a read_files test.
func readFilesFixture(t *testing.T, dir, name, content string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("create the directory: %v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write the fixture: %v", err)
	}
	return path
}

// TestReadFilesReadsSeveralFiles checks that one call returns every file,
// with line numbers.
func TestReadFilesReadsSeveralFiles(t *testing.T) {
	dir := t.TempDir()
	first := readFilesFixture(t, dir, "a.go", "package a\n")
	second := readFilesFixture(t, dir, "b.go", "package b\n\nfunc B() {}\n")

	out, err := NewReadFiles().Run(context.Background(), map[string]any{
		"paths": []string{first, second},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if !strings.Contains(out, "package a") || !strings.Contains(out, "package b") {
		t.Errorf("the output does not carry both files:\n%s", out)
	}
	if !strings.Contains(out, "1\tpackage a") {
		t.Errorf("the output has no line numbers:\n%s", out)
	}
	if !strings.Contains(out, "2 files requested, 2 read, 0 failed") {
		t.Errorf("the output does not count what it read:\n%s", out)
	}
}

// TestReadFilesReportsAMissingFileInItsOwnSection checks that one missing
// file does not lose the files that are there.
func TestReadFilesReportsAMissingFileInItsOwnSection(t *testing.T) {
	dir := t.TempDir()
	present := readFilesFixture(t, dir, "a.go", "package a\n")
	missing := filepath.Join(dir, "gone.go")

	out, err := NewReadFiles().Run(context.Background(), map[string]any{
		"paths": []string{present, missing},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if !strings.Contains(out, "package a") {
		t.Errorf("the output lost the file that is there:\n%s", out)
	}
	if !strings.Contains(out, "error:") || !strings.Contains(out, "no such file") {
		t.Errorf("the output does not report the missing file:\n%s", out)
	}
	if !strings.Contains(out, "1 read, 1 failed") {
		t.Errorf("the output does not count the failure:\n%s", out)
	}
}

// TestReadFilesRefusesTooManyFiles checks the cap.
func TestReadFilesRefusesTooManyFiles(t *testing.T) {
	paths := make([]string, 0, maxReadFiles+1)
	for i := 0; i <= maxReadFiles; i++ {
		paths = append(paths, filepath.Join(t.TempDir(), "a.go"))
	}

	if _, err := NewReadFiles().Run(context.Background(), map[string]any{"paths": paths}); err == nil {
		t.Fatal("the call returned no error: the cap was not enforced")
	}
}

// TestReadFilesRefusesAnEmptyList checks that the argument is checked.
func TestReadFilesRefusesAnEmptyList(t *testing.T) {
	tests := []struct {
		name string
		args map[string]any
	}{
		{name: "no paths", args: map[string]any{}},
		{name: "an empty list", args: map[string]any{"paths": []string{}}},
		{name: "paths that are not strings", args: map[string]any{"paths": []any{1}}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := NewReadFiles().Run(context.Background(), tt.args); err == nil {
				t.Fatal("the call returned no error")
			}
		})
	}
}

// TestReadFilesCapsTheAnswer checks that a long file does not produce an
// unbounded answer.
func TestReadFilesCapsTheAnswer(t *testing.T) {
	dir := t.TempDir()
	var content strings.Builder
	for i := 0; i < maxReadFileLines+50; i++ {
		content.WriteString("line\n")
	}
	path := readFilesFixture(t, dir, "big.txt", content.String())

	out, err := NewReadFiles().Run(context.Background(), map[string]any{"paths": []string{path}})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(out, "lines omitted") {
		t.Errorf("the output does not say what was left out:\n%s", out[:min(len(out), 300)])
	}
	if strings.Count(out, "\n") > maxReadFileLines+10 {
		t.Errorf("the output has %d lines, want at most %d", strings.Count(out, "\n"), maxReadFileLines)
	}
}
