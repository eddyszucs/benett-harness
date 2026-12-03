package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestApplyPatchReportsTheFileItCannotReach covers the two operations that
// need a file that is not there.
//
// The model has to know which file of the patch failed, so the error names
// the path of the operation.
func TestApplyPatchReportsTheFileItCannotReach(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "absent.txt")

	cases := []struct {
		name  string
		patch string
		want  []string
	}{
		{
			name: "the update of a file that does not exist",
			patch: "*** Begin Patch\n" +
				"*** Update File: " + missing + "\n" +
				"@@\n" +
				"-one\n" +
				"+two\n" +
				"*** End Patch\n",
			want: []string{"apply_patch", "read", missing},
		},
		{
			name: "the deletion of a file that does not exist",
			patch: "*** Begin Patch\n" +
				"*** Delete File: " + missing + "\n" +
				"*** End Patch\n",
			want: []string{"apply_patch", "delete", missing},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := NewApplyPatch().Run(context.Background(), map[string]any{"patch": tc.patch})
			if err == nil {
				t.Fatalf("the patch was accepted, got the output %q", out)
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the error %q does not contain %q", err, want)
				}
			}
		})
	}
}

// TestApplyPatchAppliesAHunkThatOnlyDiffersInIndentation checks the second
// attempt of the tool.
//
// A hunk whose context differs from the file only in the surrounding
// whitespace is the same hunk for the caller, and a tool that refuses it
// makes the model rewrite a patch that was already right.
func TestApplyPatchAppliesAHunkThatOnlyDiffersInIndentation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "main.go")
	writeFile(t, path, "package main\n\nfunc main() {\n\tprintln(\"old\")\n}\n")

	patch := "*** Begin Patch\n" +
		"*** Update File: " + path + "\n" +
		"@@ func main\n" +
		" func main() {\n" +
		"-  println(\"old\")\n" +
		"+  println(\"new\")\n" +
		" }\n" +
		"*** End Patch\n"

	out, err := NewApplyPatch().Run(context.Background(), map[string]any{"patch": patch})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !strings.Contains(out, "M "+path) {
		t.Errorf("the output %q does not report the modified file", out)
	}

	got := readFile(t, path)
	if !strings.Contains(got, "println(\"new\")") {
		t.Errorf("the file = %q, want the new line", got)
	}
	if strings.Contains(got, "println(\"old\")") {
		t.Errorf("the file = %q, want the old line gone", got)
	}
}

// TestApplyPatchReportsTheHintOfAFailedHunk checks that the error of a hunk
// that does not apply carries what the hunk was looking for.
//
// The model cannot fix a hunk it cannot see, so the error shows the hint and
// the context of the hunk.
func TestApplyPatchReportsTheHintOfAFailedHunk(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "main.go")
	writeFile(t, path, "one\ntwo\n")

	patch := "*** Begin Patch\n" +
		"*** Update File: " + path + "\n" +
		"@@ func main\n" +
		"-not in the file\n" +
		"+replacement\n" +
		"*** End Patch\n"

	_, err := NewApplyPatch().Run(context.Background(), map[string]any{"patch": patch})
	if err == nil {
		t.Fatal("the patch was accepted although the hunk does not apply")
	}
	if !strings.Contains(err.Error(), "(hint: func main)") {
		t.Errorf("the error %q does not carry the hint of the hunk", err)
	}
	if !strings.Contains(err.Error(), "the hunk expected") {
		t.Errorf("the error %q does not show what the hunk expected", err)
	}
}

// TestApplyPatchRefusesAPatchItCannotRead covers the patches that carry no
// work at all.
func TestApplyPatchRefusesAPatchItCannotRead(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "main.go")
	writeFile(t, path, "one\n")

	cases := []struct {
		name string
		args map[string]any
		want string
	}{
		{
			name: "no patch at all",
			args: map[string]any{},
			want: "missing patch argument",
		},
		{
			name: "a patch without an operation",
			args: map[string]any{"patch": "*** Begin Patch\n*** End Patch\n"},
			want: "the patch contains no file operations",
		},
		{
			name: "an update without a hunk",
			args: map[string]any{"patch": "*** Begin Patch\n" +
				"*** Update File: " + path + "\n" +
				"-one\n" +
				"+two\n" +
				"*** End Patch\n"},
			want: "the update has no @@ hunk",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := NewApplyPatch().Run(context.Background(), tc.args)
			if err == nil {
				t.Fatalf("the patch was accepted, got the output %q", out)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("the error %q does not contain %q", err, tc.want)
			}
		})
	}
}

// TestApplyPatchAddsAFileInANewDirectory checks that the added file brings
// its parent directories with it.
func TestApplyPatchAddsAFileInANewDirectory(t *testing.T) {
	dir := t.TempDir()
	added := filepath.Join(dir, "nested", "deep", "added.txt")

	patch := "*** Begin Patch\n" +
		"*** Add File: " + added + "\n" +
		"+hello\n" +
		"*** End Patch\n"

	if _, err := NewApplyPatch().Run(context.Background(), map[string]any{"patch": patch}); err != nil {
		t.Fatalf("Run: %v", err)
	}

	data, err := os.ReadFile(added)
	if err != nil {
		t.Fatalf("the file was not written: %v", err)
	}
	if string(data) != "hello\n" {
		t.Errorf("the file holds %q, want %q", data, "hello\n")
	}
}
