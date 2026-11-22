package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/eddyszucs/benett-harness/internal/permission"
)

// TestApprovalModalShowsTheDiff checks that the modal shows what the call
// would change, so the decision is made on the change and not on the
// arguments.
func TestApprovalModalShowsTheDiff(t *testing.T) {
	m := newTestModel(t)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	m.opts.Preview = func(permission.ToolCall) (string, error) {
		return "--- a.go\n+++ a.go\n@@ -1,1 +1,1 @@\n-old line\n+new line", nil
	}
	m.running = true

	m.Update(approvalRequestMsg{
		call: permission.ToolCall{
			Name: "write_file",
			Args: map[string]any{"path": "a.go", "content": "new line"},
		},
		respond: make(chan approvalResponse, 1),
	})

	view := m.View()
	if !strings.Contains(view, "-old line") || !strings.Contains(view, "+new line") {
		t.Errorf("the modal does not show the diff:\n%s", view)
	}
}

// TestApprovalModalSurvivesAFailingPreview checks that a call that cannot be
// previewed still shows its arguments.
func TestApprovalModalSurvivesAFailingPreview(t *testing.T) {
	m := newTestModel(t)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	m.opts.Preview = func(permission.ToolCall) (string, error) {
		return "", errPreview
	}
	m.running = true

	m.Update(approvalRequestMsg{
		call: permission.ToolCall{
			Name: "write_file",
			Args: map[string]any{"path": "a.go"},
		},
		respond: make(chan approvalResponse, 1),
	})

	view := m.View()
	if !strings.Contains(view, "write_file") {
		t.Errorf("the modal does not show the call:\n%s", view)
	}
}

// TestPreviewLinesAreCapped checks that a long diff is cut, and that the
// cut is announced.
func TestPreviewLinesAreCapped(t *testing.T) {
	var lines []string
	for i := 0; i < 40; i++ {
		lines = append(lines, "line")
	}

	got := previewLines(strings.Join(lines, "\n"), 10)
	if len(got) != 11 {
		t.Fatalf("got %d lines, want ten and the marker", len(got))
	}
	if !strings.Contains(got[10], "30 more lines") {
		t.Errorf("the marker %q does not say how much was cut", got[10])
	}
}

// errPreview is the failure of a preview that cannot be rendered.
var errPreview = errPreviewType{}

type errPreviewType struct{}

func (errPreviewType) Error() string { return "no preview" }
