package tools

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

// grepFixture writes a file with the given lines and returns its directory.
func grepFixture(t *testing.T, name string, lines ...string) string {
	t.Helper()
	dir := t.TempDir()
	writeFixture(t, filepath.Join(dir, name), strings.Join(lines, "\n")+"\n")
	return dir
}

// TestGrepShowsContextLines checks that the lines around a match are
// reported.
func TestGrepShowsContextLines(t *testing.T) {
	dir := grepFixture(t, "code.go",
		"package main",
		"",
		"func main() {",
		"	println(\"needle\")",
		"}",
	)

	out, err := NewGrep().Run(context.Background(), map[string]any{
		"pattern":     "needle",
		"path":        dir,
		"output_mode": "content",
		"context":     2,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	lines := nonEmptyLines(out)
	if len(lines) != 4 {
		t.Fatalf("got %d lines, want the match and three lines of context: %q", len(lines), out)
	}
	if !strings.Contains(lines[1], "func main() {") {
		t.Errorf("line %q does not carry the context before the match", lines[1])
	}
	if !strings.Contains(lines[2], "needle") {
		t.Errorf("line %q is not the match", lines[2])
	}
	if !strings.Contains(lines[3], "}") {
		t.Errorf("line %q does not carry the context after the match", lines[3])
	}
	// A context line is marked apart from a match, so the model can tell
	// them apart.
	if !strings.Contains(lines[1], "code.go-3-") {
		t.Errorf("line %q is not marked as a context line", lines[1])
	}
	if !strings.Contains(lines[2], "code.go:4:") {
		t.Errorf("line %q is not marked as a match", lines[2])
	}
}

// TestGrepContextNeedsContentMode checks that the argument is not silently
// ignored.
func TestGrepContextNeedsContentMode(t *testing.T) {
	dir := grepFixture(t, "code.go", "needle")

	_, err := NewGrep().Run(context.Background(), map[string]any{
		"pattern": "needle",
		"path":    dir,
		"context": 2,
	})
	if err == nil {
		t.Fatal("context in files mode returned no error: the argument would be ignored")
	}
}

// TestGrepSearchesSeveralPatterns checks that the extra patterns are
// alternatives of the first one.
func TestGrepSearchesSeveralPatterns(t *testing.T) {
	dir := grepFixture(t, "code.go", "alpha", "beta", "gamma")

	out, err := NewGrep().Run(context.Background(), map[string]any{
		"pattern":  "alpha",
		"patterns": []string{"beta", "gamma"},
		"path":     dir,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	lines := nonEmptyLines(out)
	if len(lines) != 3 {
		t.Fatalf("got %d lines, want three matches: %q", len(lines), out)
	}
}

// TestGrepPagesThroughTheMatches checks that offset and limit walk the
// results.
func TestGrepPagesThroughTheMatches(t *testing.T) {
	dir := t.TempDir()
	var content strings.Builder
	for i := 0; i < 10; i++ {
		content.WriteString("needle\n")
	}
	writeFixture(t, filepath.Join(dir, "many.txt"), content.String())

	first, err := NewGrep().Run(context.Background(), map[string]any{
		"pattern": "needle",
		"path":    dir,
		"limit":   4,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if lines := nonEmptyLines(first); len(lines) != 5 {
		t.Fatalf("got %d lines, want four matches and a marker: %q", len(lines), first)
	}

	second, err := NewGrep().Run(context.Background(), map[string]any{
		"pattern": "needle",
		"path":    dir,
		"offset":  4,
		"limit":   4,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	secondLines := nonEmptyLines(second)
	if len(secondLines) != 5 {
		t.Fatalf("got %d lines, want four matches and a marker: %q", len(secondLines), second)
	}
	if !strings.Contains(secondLines[4], "use offset=8") {
		t.Errorf("marker %q does not point at the next page", secondLines[4])
	}
	if !strings.Contains(secondLines[0], ":5") {
		t.Errorf("the second page starts at %q, want the fifth match", secondLines[0])
	}
}

// TestGrepRejectsBadArguments checks that the arguments are checked instead
// of being ignored.
func TestGrepRejectsBadArguments(t *testing.T) {
	tests := []struct {
		name string
		args map[string]any
	}{
		{name: "a negative context", args: map[string]any{"pattern": "x", "context": -1}},
		{name: "a negative offset", args: map[string]any{"pattern": "x", "offset": -1}},
		{name: "a zero limit", args: map[string]any{"pattern": "x", "limit": 0}},
		{name: "an invalid output mode", args: map[string]any{"pattern": "x", "output_mode": "nonsense"}},
		{name: "patterns that are not strings", args: map[string]any{"pattern": "x", "patterns": []any{1}}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := NewGrep().Run(context.Background(), tt.args); err == nil {
				t.Fatal("the call returned no error")
			}
		})
	}
}
