package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestTheFilesystemToolsRefuseWhatTheyCannotRead covers the errors of the
// filesystem tools: a file that is not there, a directory where a file is
// expected and a path that does not exist at all.
//
// The messages are the contract with the model: they name the tool and the
// path, so a model that reads the error knows what it has to fix.
func TestTheFilesystemToolsRefuseWhatTheyCannotRead(t *testing.T) {
	dir := t.TempDir()

	missing := filepath.Join(dir, "absent.txt")
	sub := filepath.Join(dir, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatalf("create directory: %v", err)
	}
	present := filepath.Join(dir, "present.txt")
	if err := os.WriteFile(present, []byte("hello\n"), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	cases := []struct {
		name string
		tool Tool
		args map[string]any
		// want are the fragments the error has to carry.
		want []string
	}{
		{
			name: "read_file on a file that does not exist",
			tool: NewReadFile(),
			args: map[string]any{"path": missing},
			want: []string{"read_file", missing, "no such file or directory"},
		},
		{
			name: "read_file on a directory instead of a file",
			tool: NewReadFile(),
			args: map[string]any{"path": sub},
			want: []string{"read_file", sub},
		},
		{
			name: "edit_file on a file that does not exist",
			tool: NewEditFile(),
			args: map[string]any{"path": missing, "old_string": "a", "new_string": "b"},
			want: []string{"edit_file", missing, "no such file or directory"},
		},
		{
			name: "write_file on a directory instead of a file",
			tool: NewWriteFile(),
			args: map[string]any{"path": sub, "content": "hello\n"},
			want: []string{"write_file", sub},
		},
		{
			name: "ls on a directory that does not exist",
			tool: NewLs(),
			args: map[string]any{"path": filepath.Join(dir, "absent-dir")},
			want: []string{"ls", filepath.Join(dir, "absent-dir"), "no such file or directory"},
		},
		{
			name: "ls on a file instead of a directory",
			tool: NewLs(),
			args: map[string]any{"path": present},
			want: []string{"ls", present},
		},
		{
			name: "glob in a directory that does not exist",
			tool: NewGlob(),
			args: map[string]any{"pattern": "**/*.go", "path": filepath.Join(dir, "absent-dir")},
			want: []string{"glob", "**/*.go"},
		},
		{
			name: "grep in a directory that does not exist",
			tool: NewGrep(),
			args: map[string]any{"pattern": "x", "path": filepath.Join(dir, "absent-dir")},
			want: []string{"grep", filepath.Join(dir, "absent-dir")},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := tc.tool.Run(context.Background(), tc.args)
			if err == nil {
				t.Fatalf("the call was accepted, got the output %q", out)
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the error %q does not contain %q", err, want)
				}
			}
		})
	}
}

// TestTheToolsDoNotConfineThePath documents where the confinement of the
// paths lives.
//
// The tools are the bottom layer of the harness: they read and write the path
// they are given. The permission layer is what keeps a write inside the
// working directory, because it is the layer that knows the directory of the
// session and the allowlist of the user. A tool that confined the path
// itself would put the rule in two places, and the two would drift apart.
func TestTheToolsDoNotConfineThePath(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "outside.txt")
	if err := os.WriteFile(path, []byte("outside\n"), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	out, err := NewReadFile().Run(context.Background(), map[string]any{"path": path})
	if err != nil {
		t.Fatalf("the read of a file outside the working directory failed: %v", err)
	}
	if !strings.Contains(out, "outside") {
		t.Fatalf("the output %q does not carry the content of the file", out)
	}
}

// TestReadFileReportsTheEncodingOfTheFile checks the marker of a file that is
// not valid UTF-8.
//
// The model cannot read the bytes of such a file as text, so the tool says
// so instead of handing over a result the model cannot use.
func TestReadFileReportsTheEncodingOfTheFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "binary.txt")
	if err := os.WriteFile(path, []byte{0xff, 0xfe, 'h', 'i'}, 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	out, err := NewReadFile().Run(context.Background(), map[string]any{"path": path})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(out, "not valid UTF-8") {
		t.Fatalf("the output %q does not report the encoding of the file", out)
	}
}

// TestReadFilesReportsTheEncodingAndNumbersTheLines covers the survey tool:
// the header of every section states the size of the file, the lines are
// numbered from one, and a file that is not valid UTF-8 is marked.
func TestReadFilesReportsTheEncodingAndNumbersTheLines(t *testing.T) {
	dir := t.TempDir()

	text := filepath.Join(dir, "in.txt")
	if err := os.WriteFile(text, []byte("first\nsecond\n"), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	binary := filepath.Join(dir, "binary.bin")
	if err := os.WriteFile(binary, []byte{0xff, 0x00, 'h'}, 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	out, err := NewReadFiles().Run(context.Background(), map[string]any{
		"paths": []any{text, binary},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if want := "--- " + text + " | 2 lines | 13 bytes"; !strings.Contains(out, want) {
		t.Errorf("the output does not carry the header %q:\n%s", want, out)
	}
	for _, want := range []string{"1\tfirst", "2\tsecond"} {
		if !strings.Contains(out, want) {
			t.Errorf("the output does not carry the numbered line %q:\n%s", want, out)
		}
	}
	if !strings.Contains(out, "not valid UTF-8") {
		t.Errorf("the output does not report the encoding of the binary file:\n%s", out)
	}
	if want := "2 files requested, 2 read, 0 failed"; !strings.Contains(out, want) {
		t.Errorf("the output does not carry the summary %q:\n%s", want, out)
	}
}

// TestReadFilesReportsAFileItCannotRead checks that one missing file does
// not fail the whole survey: the file is reported in its own section.
func TestReadFilesReportsAFileItCannotRead(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "absent.txt")

	out, err := NewReadFiles().Run(context.Background(), map[string]any{
		"paths": []any{missing},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(out, "error:") {
		t.Errorf("the output does not report the failure:\n%s", out)
	}
	if want := "1 files requested, 0 read, 1 failed"; !strings.Contains(out, want) {
		t.Errorf("the output does not carry the summary %q:\n%s", want, out)
	}
}

// TestGrepRefusesTheArgumentsItCannotUse covers the arguments of the search
// that contradict each other.
//
// A search that ignores the context in the files mode, or that pages with a
// negative offset, would answer something the model did not ask for.
func TestGrepRefusesTheArgumentsItCannotUse(t *testing.T) {
	dir := t.TempDir()
	writeFixture(t, filepath.Join(dir, "main.go"), "package main\n")

	cases := []struct {
		name string
		args map[string]any
		want string
	}{
		{
			name: "an unknown output mode",
			args: map[string]any{"pattern": "x", "path": dir, "output_mode": "lines"},
			want: "invalid output_mode",
		},
		{
			name: "the context without the content mode",
			args: map[string]any{"pattern": "x", "path": dir, "context": 2},
			want: "context needs output_mode",
		},
		{
			name: "a negative offset",
			args: map[string]any{"pattern": "x", "path": dir, "offset": -1},
			want: "offset must not be negative",
		},
		{
			name: "a limit of zero",
			args: map[string]any{"pattern": "x", "path": dir, "limit": 0},
			want: "limit must be 1 or greater",
		},
		{
			name: "a negative context",
			args: map[string]any{"pattern": "x", "path": dir, "output_mode": "content", "context": -1},
			want: "context must not be negative",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := NewGrep().Run(context.Background(), tc.args)
			if err == nil {
				t.Fatalf("the call was accepted, got the output %q", out)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("the error %q does not contain %q", err, tc.want)
			}
		})
	}
}

// TestGrepReportsTheContextAroundAMatch checks the lines around a match.
//
// The lines of the context are separated from the line of the match, so the
// model can tell what matched and what was only shown around it.
func TestGrepReportsTheContextAroundAMatch(t *testing.T) {
	dir := t.TempDir()
	writeFixture(t, filepath.Join(dir, "main.go"), "one\ntwo\nneedle\nfour\nfive\n")

	out, err := NewGrep().Run(context.Background(), map[string]any{
		"pattern":     "needle",
		"path":        dir,
		"output_mode": "content",
		"context":     1,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	for _, want := range []string{"main.go-2-two", "main.go:3:needle", "main.go-4-four"} {
		if !strings.Contains(out, want) {
			t.Errorf("the output does not carry %q:\n%s", want, out)
		}
	}
}

// TestGrepSkipsBinaryFiles checks that a file that is not text is skipped
// instead of filling the answer with bytes the model cannot read.
func TestGrepSkipsBinaryFiles(t *testing.T) {
	dir := t.TempDir()
	writeFixture(t, filepath.Join(dir, "main.go"), "package main\n\nfunc needle() {}\n")
	if err := os.WriteFile(filepath.Join(dir, "blob.bin"), []byte{0x00, 'n', 'e', 'e', 'd', 'l', 'e'}, 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	out, err := NewGrep().Run(context.Background(), map[string]any{
		"pattern": "needle",
		"path":    dir,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if strings.Contains(out, "blob.bin") {
		t.Errorf("the output carries the binary file:\n%s", out)
	}
	if !strings.Contains(out, "main.go") {
		t.Errorf("the output does not carry the text file:\n%s", out)
	}
}
