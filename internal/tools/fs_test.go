package tools

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestReadFile covers the line numbering, the line ending normalization and
// the window selection.
func TestReadFile(t *testing.T) {
	cases := []struct {
		name    string
		content string
		args    map[string]any
		want    string
		wantErr string
	}{
		{
			name:    "crlf becomes lf and lines are numbered",
			content: "one\r\ntwo\r\nthree\r\n",
			want:    "1\tone\n2\ttwo\n3\tthree\n",
		},
		{
			name:    "offset and limit select a window",
			content: "a\nb\nc\nd\ne\n",
			args:    map[string]any{"offset": 2, "limit": 2},
			want:    "2\tb\n3\tc\n",
		},
		{
			name:    "offset alone starts at the given line",
			content: "a\nb\nc\n",
			args:    map[string]any{"offset": 3},
			want:    "3\tc\n",
		},
		{
			name:    "offset beyond the end is an error",
			content: "a\nb\n",
			args:    map[string]any{"offset": 9},
			wantErr: "offset 9 is beyond the end of the file (2 lines)",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "file.txt")
			if err := os.WriteFile(path, []byte(tc.content), 0o644); err != nil {
				t.Fatalf("write fixture: %v", err)
			}

			args := map[string]any{"path": path}
			for k, v := range tc.args {
				args[k] = v
			}
			out, err := NewReadFile().Run(context.Background(), args)
			if tc.wantErr != "" {
				if err == nil {
					t.Fatalf("expected an error containing %q, got output %q", tc.wantErr, out)
				}
				if !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error %q does not contain %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if out != tc.want {
				t.Fatalf("got %q, want %q", out, tc.want)
			}
		})
	}
}

// TestReadFileMissingFile checks that the error names the path.
func TestReadFileMissingFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "absent.txt")

	out, err := NewReadFile().Run(context.Background(), map[string]any{"path": path})
	if err == nil {
		t.Fatalf("expected an error, got output %q", out)
	}
	if !strings.Contains(err.Error(), path) {
		t.Fatalf("error %q does not name the path %q", err, path)
	}
	if !strings.Contains(err.Error(), "no such file or directory") {
		t.Fatalf("error %q does not report the missing file", err)
	}
}

// TestReadFileTruncates checks the marker that announces the omitted lines.
func TestReadFileTruncates(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "big.txt")
	var content strings.Builder
	for i := 1; i <= 2500; i++ {
		fmt.Fprintf(&content, "line %d\n", i)
	}
	writeFixture(t, path, content.String())

	out, err := NewReadFile().Run(context.Background(), map[string]any{"path": path})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	lines := nonEmptyLines(out)
	if len(lines) != maxReadLines+1 {
		t.Fatalf("got %d lines, want %d numbered lines and a marker", len(lines), maxReadLines)
	}
	if want := "… [truncated 500 lines]"; lines[maxReadLines] != want {
		t.Fatalf("marker is %q, want %q", lines[maxReadLines], want)
	}
}

// TestWriteFile checks that the parent directories are created and that the
// content is written with LF line endings.
func TestWriteFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "deep", "out.txt")

	out, err := NewWriteFile().Run(context.Background(), map[string]any{
		"path":    path,
		"content": "hello\r\nworld\r\n",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(out, path) {
		t.Fatalf("output %q does not state the path", out)
	}
	if !strings.Contains(out, "12 bytes") {
		t.Fatalf("output %q does not state the number of bytes written", out)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	if string(data) != "hello\nworld\n" {
		t.Fatalf("file holds %q, want %q", data, "hello\nworld\n")
	}
}

// TestEditFile covers the unique replacement, the ambiguous match and the
// replace_all flag.
func TestEditFile(t *testing.T) {
	cases := []struct {
		name       string
		content    string
		args       map[string]any
		wantFile   string
		wantOutput string
		wantErr    string
	}{
		{
			name:       "unique occurrence is replaced",
			content:    "alpha\nbeta\ngamma\n",
			args:       map[string]any{"old_string": "beta", "new_string": "delta"},
			wantFile:   "alpha\ndelta\ngamma\n",
			wantOutput: "1 replacement",
		},
		{
			name:     "ambiguous match is refused",
			content:  "alpha\nbeta\nalpha\n",
			args:     map[string]any{"old_string": "alpha", "new_string": "delta"},
			wantFile: "alpha\nbeta\nalpha\n",
			wantErr:  "occurs 2 times",
		},
		{
			name:       "replace_all replaces every occurrence",
			content:    "alpha\nbeta\nalpha\n",
			args:       map[string]any{"old_string": "alpha", "new_string": "delta", "replace_all": true},
			wantFile:   "delta\nbeta\ndelta\n",
			wantOutput: "2 replacements",
		},
		{
			name:     "empty old_string is refused",
			content:  "alpha\n",
			args:     map[string]any{"old_string": "", "new_string": "delta"},
			wantFile: "alpha\n",
			wantErr:  "old_string must not be empty",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "file.txt")
			if err := os.WriteFile(path, []byte(tc.content), 0o644); err != nil {
				t.Fatalf("write fixture: %v", err)
			}

			args := map[string]any{"path": path}
			for k, v := range tc.args {
				args[k] = v
			}
			out, err := NewEditFile().Run(context.Background(), args)
			if tc.wantErr != "" {
				if err == nil {
					t.Fatalf("expected an error containing %q, got output %q", tc.wantErr, out)
				}
				if !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error %q does not contain %q", err, tc.wantErr)
				}
			} else {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if !strings.Contains(out, path) {
					t.Fatalf("output %q does not state the path", out)
				}
				if !strings.Contains(out, tc.wantOutput) {
					t.Fatalf("output %q does not contain %q", out, tc.wantOutput)
				}
			}

			data, readErr := os.ReadFile(path)
			if readErr != nil {
				t.Fatalf("read back: %v", readErr)
			}
			if string(data) != tc.wantFile {
				t.Fatalf("file holds %q, want %q", data, tc.wantFile)
			}
		})
	}
}

// TestGlob checks that the ** pattern walks the tree and that .git is never
// matched.
func TestGlob(t *testing.T) {
	dir := t.TempDir()
	writeFixture(t, filepath.Join(dir, "top.go"), "package top\n")
	writeFixture(t, filepath.Join(dir, "app", "code", "deep.go"), "package deep\n")
	writeFixture(t, filepath.Join(dir, "app", "notes.txt"), "notes\n")
	writeFixture(t, filepath.Join(dir, ".git", "hidden.go"), "package hidden\n")

	out, err := NewGlob().Run(context.Background(), map[string]any{
		"pattern": "**/*.go",
		"path":    dir,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	lines := nonEmptyLines(out)
	want := []string{
		filepath.Join(dir, "app", "code", "deep.go"),
		filepath.Join(dir, "top.go"),
	}
	if len(lines) != len(want) {
		t.Fatalf("got %v, want %v", lines, want)
	}
	for i := range want {
		if lines[i] != want[i] {
			t.Fatalf("got %v, want %v", lines, want)
		}
	}
	for _, line := range lines {
		if strings.Contains(filepath.ToSlash(line), "/.git/") {
			t.Fatalf("glob matched inside .git: %q", line)
		}
	}
}

// TestGlobAbsolutePattern checks that an absolute pattern is matched and
// reported with absolute paths.
func TestGlobAbsolutePattern(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app", "code", "deep.go")
	writeFixture(t, path, "package deep\n")

	out, err := NewGlob().Run(context.Background(), map[string]any{
		"pattern": filepath.ToSlash(filepath.Join(dir, "app", "**", "*.go")),
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	lines := nonEmptyLines(out)
	if len(lines) != 1 || lines[0] != path {
		t.Fatalf("got %v, want %q", lines, path)
	}
}

// TestGrep covers the content mode, the glob filter and the ignore_case flag.
func TestGrep(t *testing.T) {
	dir := t.TempDir()
	writeFixture(t, filepath.Join(dir, "main.go"), "package main\n\nfunc Main() {}\n")
	writeFixture(t, filepath.Join(dir, "notes.txt"), "func Other() {}\n")

	t.Run("content mode reports the matching line", func(t *testing.T) {
		out, err := NewGrep().Run(context.Background(), map[string]any{
			"pattern":     "func Main",
			"path":        dir,
			"output_mode": "content",
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		want := filepath.Join(dir, "main.go") + ":3:func Main() {}"
		if !strings.Contains(out, want) {
			t.Fatalf("output %q does not contain %q", out, want)
		}
	})

	t.Run("glob filter limits the files searched", func(t *testing.T) {
		out, err := NewGrep().Run(context.Background(), map[string]any{
			"pattern":     "func ",
			"path":        dir,
			"glob":        "*.go",
			"output_mode": "content",
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !strings.Contains(out, "main.go") {
			t.Fatalf("output %q does not contain the go file", out)
		}
		if strings.Contains(out, "notes.txt") {
			t.Fatalf("output %q contains the filtered out file", out)
		}
	})

	t.Run("ignore_case changes the matching", func(t *testing.T) {
		out, err := NewGrep().Run(context.Background(), map[string]any{
			"pattern": "FUNC MAIN",
			"path":    dir,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if out != "" {
			t.Fatalf("expected no match, got %q", out)
		}

		out, err = NewGrep().Run(context.Background(), map[string]any{
			"pattern":     "FUNC MAIN",
			"path":        dir,
			"ignore_case": true,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !strings.Contains(out, "main.go") {
			t.Fatalf("output %q does not contain the go file", out)
		}
	})

	t.Run("an invalid pattern is an error", func(t *testing.T) {
		out, err := NewGrep().Run(context.Background(), map[string]any{
			"pattern": "func(",
			"path":    dir,
		})
		if err == nil {
			t.Fatalf("expected an error, got output %q", out)
		}
		if !strings.Contains(err.Error(), "invalid pattern") {
			t.Fatalf("error %q does not report the invalid pattern", err)
		}
	})
}

// TestGlobDoubleStarMatchesZeroSegments checks that "**" also matches no
// segment at all.
func TestGlobDoubleStarMatchesZeroSegments(t *testing.T) {
	dir := t.TempDir()
	writeFixture(t, filepath.Join(dir, "app", "top.go"), "package top\n")
	writeFixture(t, filepath.Join(dir, "app", "code", "deep.go"), "package deep\n")

	out, err := NewGlob().Run(context.Background(), map[string]any{
		"pattern": "app/**/*.go",
		"path":    dir,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	lines := nonEmptyLines(out)
	if len(lines) != 2 {
		t.Fatalf("got %v, want two matches", lines)
	}
	for _, line := range lines {
		if !strings.Contains(filepath.ToSlash(line), "/app/") {
			t.Fatalf("match %q is not below app", line)
		}
	}
}

// TestGrepCapsMatches checks the marker that announces the omitted matches.
func TestGrepCapsMatches(t *testing.T) {
	dir := t.TempDir()
	var content strings.Builder
	for i := 0; i < 150; i++ {
		content.WriteString("needle\n")
	}
	writeFixture(t, filepath.Join(dir, "many.txt"), content.String())

	out, err := NewGrep().Run(context.Background(), map[string]any{
		"pattern": "needle",
		"path":    dir,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	lines := nonEmptyLines(out)
	if len(lines) != maxGrepMatches+1 {
		t.Fatalf("got %d lines, want %d matches and a marker", len(lines), maxGrepMatches)
	}
	// The marker tells the model how to reach the matches that were left
	// out, not only that there are more.
	want := "… [100 matches shown, more follow: use offset=100 to see them]"
	if lines[maxGrepMatches] != want {
		t.Fatalf("marker is %q, want %q", lines[maxGrepMatches], want)
	}
}

// TestLs checks that the directories come first and that the names are
// sorted.
func TestLs(t *testing.T) {
	dir := t.TempDir()
	writeFixture(t, filepath.Join(dir, "b.txt"), "b\n")
	writeFixture(t, filepath.Join(dir, "a.txt"), "a\n")
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatalf("create directory: %v", err)
	}

	out, err := NewLs().Run(context.Background(), map[string]any{"path": dir})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	lines := nonEmptyLines(out)
	if len(lines) != 3 {
		t.Fatalf("got %d lines %v, want 3", len(lines), lines)
	}
	wantNames := []string{"sub", "a.txt", "b.txt"}
	wantModes := []string{"d", "-", "-"}
	for i, line := range lines {
		if got := lsName(line); got != wantNames[i] {
			t.Fatalf("line %d is %q, want the name %q", i, line, wantNames[i])
		}
		if got := lsMode(line); got != wantModes[i] {
			t.Fatalf("line %d is %q, want the mode %q", i, line, wantModes[i])
		}
	}
}

// TestLsRecursive checks that the tree is walked and that .git is skipped.
func TestLsRecursive(t *testing.T) {
	dir := t.TempDir()
	writeFixture(t, filepath.Join(dir, "sub", "deep", "file.txt"), "x\n")
	writeFixture(t, filepath.Join(dir, ".git", "config"), "x\n")

	out, err := NewLs().Run(context.Background(), map[string]any{"path": dir, "recursive": true})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(out, "file.txt") {
		t.Fatalf("output %q does not contain the nested file", out)
	}
	if strings.Contains(out, gitDirName) {
		t.Fatalf("output %q contains the .git directory", out)
	}
}

// writeFixture writes a file, creating its parent directories.
func writeFixture(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("create parent directory: %v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
}

// nonEmptyLines splits tool output into its non-empty lines.
func nonEmptyLines(out string) []string {
	var lines []string
	for _, line := range strings.Split(out, "\n") {
		if line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

// lsName returns the name field of an ls listing line.
func lsName(line string) string {
	fields := strings.Fields(line)
	if len(fields) < 4 {
		return ""
	}
	return fields[len(fields)-1]
}

// lsMode returns the mode field of an ls listing line.
func lsMode(line string) string {
	fields := strings.Fields(line)
	if len(fields) < 4 {
		return ""
	}
	return fields[0]
}
