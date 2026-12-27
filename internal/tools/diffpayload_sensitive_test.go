package tools

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

// sensitiveTo returns a sensitive-path predicate that flags exactly path.
func sensitiveTo(path string) func(string) bool {
	return func(p string) bool { return p == path }
}

// TestWriteFileSensitiveTargetHasSummaryOnly checks that writing to a
// sensitive path never returns the old contents in a diff: the summary line
// alone is the result.
func TestWriteFileSensitiveTargetHasSummaryOnly(t *testing.T) {
	cases := []struct {
		name   string
		option func(path string) Option
	}{
		{
			name: "entry check",
			option: func(path string) Option {
				return WithSensitivePath(sensitiveTo(path))
			},
		},
		{
			name: "root check",
			option: func(path string) Option {
				return WithSensitiveRootPath(sensitiveTo(path))
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "secret.go")
			const canary = "OLD-SECRET-CANARY"
			writeFixture(t, path, canary+"\n")

			out, err := NewWriteFile(tc.option(path)).Run(context.Background(), map[string]any{
				"path":    path,
				"content": "new content\n",
			})
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			want := fmt.Sprintf("wrote %s (%d bytes)", path, len("new content\n"))
			if out != want {
				t.Errorf("output = %q, want summary only %q", out, want)
			}
			if strings.Contains(out, canary) {
				t.Errorf("the result leaked the old sensitive content: %q", out)
			}
		})
	}
}

// TestEditFileSensitiveTargetHasSummaryOnly checks that editing a sensitive
// file still writes the change but carries no diff.
func TestEditFileSensitiveTargetHasSummaryOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "secret.go")
	const canary = "OLD-SECRET-CANARY"
	writeFixture(t, path, canary+"\nplain\n")

	out, err := NewEditFile(
		WithSensitivePath(sensitiveTo(path)),
		WithSensitiveRootPath(sensitiveTo(path)),
	).Run(context.Background(), map[string]any{
		"path":       path,
		"old_string": canary,
		"new_string": "replacement line",
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	want := fmt.Sprintf("edited %s (1 replacement)", path)
	if out != want {
		t.Errorf("output = %q, want summary only %q", out, want)
	}
	if strings.Contains(out, canary) || strings.Contains(out, "---") {
		t.Errorf("the result carries a diff for a sensitive target: %q", out)
	}
	if got := readFile(t, path); got != "replacement line\nplain\n" {
		t.Errorf("the file holds %q, want the edit applied", got)
	}
}

// TestApplyPatchSensitiveFileIsLeftOutOfTheDiff checks that a patch touching
// a sensitive and an ordinary file shows only the ordinary diff; the summary
// keeps its lines for both files.
func TestApplyPatchSensitiveFileIsLeftOutOfTheDiff(t *testing.T) {
	dir := t.TempDir()
	normal := filepath.Join(dir, "normal.go")
	secret := filepath.Join(dir, "secret.go")
	writeFile(t, normal, "one\ntwo\n")
	writeFile(t, secret, "OLD-SECRET-CANARY\n")

	patch := "*** Begin Patch\n" +
		"*** Update File: " + normal + "\n" +
		"@@\n" +
		"-two\n" +
		"+TWO\n" +
		"*** Update File: " + secret + "\n" +
		"@@\n" +
		"-OLD-SECRET-CANARY\n" +
		"+new\n" +
		"*** End Patch\n"

	out, err := NewApplyPatch(
		WithSensitivePath(sensitiveTo(secret)),
		WithSensitiveRootPath(sensitiveTo(secret)),
	).Run(context.Background(), map[string]any{"patch": patch})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	summary := "M " + normal + " (1 hunk)\nM " + secret + " (1 hunk)"
	if !strings.HasPrefix(out, summary+"\n\n") {
		t.Fatalf("output = %q, want the summary unchanged before the diff", out)
	}
	diff := strings.TrimPrefix(out, summary+"\n\n")
	if !strings.Contains(diff, "--- "+normal) || !strings.Contains(diff, "-two") || !strings.Contains(diff, "+TWO") {
		t.Errorf("the diff does not carry the ordinary file:\n%s", diff)
	}
	if strings.Contains(diff, "OLD-SECRET-CANARY") || strings.Contains(diff, secret) {
		t.Errorf("the diff leaked the sensitive file:\n%s", diff)
	}
	if got := readFile(t, secret); got != "new\n" {
		t.Errorf("the sensitive file holds %q, want the patch applied", got)
	}
}

// TestApplyPatchSensitiveOnlyHasSummaryOnly checks that a patch whose files
// are all sensitive carries only the summary lines.
func TestApplyPatchSensitiveOnlyHasSummaryOnly(t *testing.T) {
	dir := t.TempDir()
	secret := filepath.Join(dir, "secret.go")
	writeFile(t, secret, "OLD-SECRET-CANARY\n")

	patch := "*** Begin Patch\n" +
		"*** Update File: " + secret + "\n" +
		"@@\n" +
		"-OLD-SECRET-CANARY\n" +
		"+new\n" +
		"*** End Patch\n"

	out, err := NewApplyPatch(WithSensitiveRootPath(sensitiveTo(secret))).Run(
		context.Background(), map[string]any{"patch": patch})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	want := "M " + secret + " (1 hunk)"
	if out != want {
		t.Errorf("output = %q, want summary only %q", out, want)
	}
	if strings.Contains(out, "OLD-SECRET-CANARY") {
		t.Errorf("the result leaked the old sensitive content: %q", out)
	}
}
