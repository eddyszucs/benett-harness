package tools

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

// TestMultiHunkDiffPayload checks the result payload emits the same hunks
// as the approval preview and still leaves an unchanged part out.
func TestMultiHunkDiffPayload(t *testing.T) {
	for _, tc := range multiHunkCases() {
		t.Run(tc.name, func(t *testing.T) {
			const path = "sample.go"
			wantLines := []string{"--- " + path, "+++ " + path}
			if tc.wantBody != "" {
				wantLines = append(wantLines, strings.Split(strings.TrimSuffix(tc.wantBody, "\n"), "\n")...)
			}
			gotLines := unifiedDiffLines(path, tc.oldText, tc.newText)
			if strings.Join(gotLines, "\n") != strings.Join(wantLines, "\n") {
				t.Errorf("unifiedDiffLines:\n got %q\nwant %q", gotLines, wantLines)
			}

			gotPayload := renderDiffPayload([]diffPart{{
				path:    path,
				oldText: tc.oldText,
				newText: tc.newText,
			}}, diffPayloadBudget)
			if tc.oldText == tc.newText {
				if gotPayload != "" {
					t.Errorf("payload = %q, want empty for unchanged text", gotPayload)
				}
				return
			}
			wantPayload := strings.Join(wantLines, "\n") + "\n"
			if gotPayload != wantPayload {
				t.Errorf("renderDiffPayload:\n got %q\nwant %q", gotPayload, wantPayload)
			}
		})
	}
}

// TestApplyPatchDeleteCarriesTheRemovedLines checks the diff of a deleted
// file: the summary is the D line and the diff shows what was removed.
func TestApplyPatchDeleteCarriesTheRemovedLines(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "old.txt")
	writeFile(t, path, "one\ntwo\n")

	patch := "*** Begin Patch\n*** Delete File: " + path + "\n*** End Patch\n"
	out, err := NewApplyPatch().Run(context.Background(), map[string]any{"patch": patch})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	summary := "D " + path
	diff := assertBoundedDiff(t, out, summary)
	for _, want := range []string{"--- " + path, "+++ " + path, "-one", "-two"} {
		if !strings.Contains(diff, want) {
			t.Errorf("the diff does not contain %q:\n%s", want, diff)
		}
	}
}

// TestEditFileUnchangedDiffIsLeftOut checks that an edit that leaves the
// text the same carries only its summary.
func TestEditFileUnchangedDiffIsLeftOut(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "same.txt")
	writeFixture(t, path, "one\ntwo\n")

	out, err := NewEditFile().Run(context.Background(), map[string]any{
		"path":       path,
		"old_string": "two",
		"new_string": "two",
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	want := "edited " + path + " (1 replacement)"
	if out != want {
		t.Errorf("output = %q, want %q: an unchanged edit carries no diff", out, want)
	}
}

// TestRenderDiffPayloadTinyBudgetStaysWithinBudget checks the edge of the
// cap: a budget smaller than the truncation marker still yields valid UTF-8
// within the budget.
func TestRenderDiffPayloadTinyBudgetStaysWithinBudget(t *testing.T) {
	cases := []struct {
		name   string
		budget int
		text   string
	}{
		{name: "below the marker length", budget: 5, text: strings.Repeat("é", 100)},
		{name: "zero budget", budget: 0, text: "x"},
		{name: "exactly the marker length", budget: len(diffTruncatedMarker) + 1, text: strings.Repeat("x", 1000)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := renderDiffPayload([]diffPart{{path: "a.txt", newText: tc.text}}, tc.budget)
			if tc.budget <= 0 {
				if got != "" {
					t.Errorf("payload = %q, want empty for a non-positive budget", got)
				}
				return
			}
			if len(got) > tc.budget {
				t.Errorf("payload is %d bytes, want at most %d: %q", len(got), tc.budget, got)
			}
			if !utf8.ValidString(got) {
				t.Errorf("payload is not valid UTF-8: %q", got)
			}
		})
	}
}
